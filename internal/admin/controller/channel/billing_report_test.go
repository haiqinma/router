package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestProviderReportPaginationAndWindowConsistency(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.ChannelProviderUsageReportBucket{}, &model.ChannelProviderUsageReportSyncState{}); err != nil {
		t.Fatal(err)
	}
	const start = int64(1788220800)
	query := billingServiceQueryRequest{ChannelID: "channel", Adapter: "openai"}
	requests := 0
	configureBillingServiceForTest(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req billingServiceReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if requests == 1 && req.Cursor != "" || requests == 2 && req.Cursor != "next" {
			t.Errorf("unexpected page cursor %q", req.Cursor)
		}
		if req.BucketWidth != "1d" || !sameStringValues(req.GroupBy, []string{"line_item"}) {
			t.Errorf("invalid OpenAI costs defaults %+v", req)
		}
		cost := float64(requests)
		page := billingServiceReportPage{
			ChannelID: query.ChannelID, Adapter: query.Adapter, ReportType: "cost", Granularity: "aggregate",
			HasMore: requests == 1, FetchedAt: time.Now().UTC(),
			Buckets: []billingServiceReportBucket{{BucketID: "stable-bucket", StartTime: time.Unix(start, 0), EndTime: time.Unix(start+86400, 0), Cost: &cost, Currency: "USD"}},
		}
		if page.HasMore {
			page.NextCursor = "next"
		}
		_ = json.NewEncoder(w).Encode(billingServiceReportResponse{Data: page})
	}, "")
	runPage := func(startAt, endAt int64) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := syncChannelProviderReportPage(context.Background(), tx, query, "cost", startAt, endAt, "", nil)
			return err
		})
	}
	if err := runPage(start, start+86400); err != nil {
		t.Fatal(err)
	}
	err = runPage(start+86400, start+2*86400)
	var conflict *channelProviderUsageSyncError
	if !errors.As(err, &conflict) || conflict.status != http.StatusConflict || requests != 1 {
		t.Fatalf("window change should fail before fetching, requests=%d err=%v", requests, err)
	}
	if err := runPage(0, 0); err != nil {
		t.Fatal(err)
	}
	state, err := model.GetChannelProviderUsageReportSyncStateWithDB(db, query.ChannelID, query.Adapter, "cost")
	if err != nil || state.Cursor != "" || state.LastSuccessAt == 0 {
		t.Fatalf("invalid completed state %+v %v", state, err)
	}
	var rows []model.ChannelProviderUsageReportBucket
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].CostAmount == nil || *rows[0].CostAmount != 2 {
		t.Fatalf("expected idempotent page update %+v %v", rows, err)
	}

	rollback := fmt.Errorf("simulate commit failure")
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := syncChannelProviderReportPage(context.Background(), tx, query, "cost", start, start+86400, "", nil)
		if err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := db.Find(&rows).Error; err != nil || *rows[0].CostAmount != 2 {
		t.Fatalf("rolled back page changed bucket %+v %v", rows, err)
	}
}

func TestFetchProviderReportRejectsWrongScope(t *testing.T) {
	configureBillingServiceForTest(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(billingServiceReportResponse{Data: billingServiceReportPage{
			ChannelID: "other-channel", Adapter: "openai", ReportType: "usage", Granularity: "aggregate",
		}})
	}, "")
	_, err := fetchBillingReport(context.Background(), billingServiceReportRequest{ChannelID: "channel", Adapter: "openai", ReportType: "usage"})
	if err == nil {
		t.Fatal("mismatched report scope must fail")
	}
}
