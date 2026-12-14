package model

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestChannelTestHealthQueriesMatchHistoricalNormalization(t *testing.T) {
	db := newChannelTestResultLatestTestDB(t)
	// Allow legacy aliases and multiple endpoints in a round, independently of
	// the primary-key version used by a new SQLite schema.
	if err := db.Exec("ALTER TABLE channel_tests RENAME TO channel_tests_schema").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE channel_tests AS SELECT * FROM channel_tests_schema WHERE 1 = 0").Error; err != nil {
		t.Fatal(err)
	}
	rows := []ChannelTest{}
	for _, channelID := range []string{"c1", "c2", "unselected"} {
		for modelIndex := 0; modelIndex < 12; modelIndex++ {
			for round := int64(1); round <= 100; round++ {
				for _, endpoint := range []string{ChannelModelEndpointResponses, ChannelModelEndpointChat} {
					rows = append(rows, ChannelTest{
						ChannelId: channelID, Model: fmt.Sprintf("model-%d", modelIndex), Round: round,
						Type: ProviderModelTypeText, Endpoint: endpoint, Status: ChannelTestStatusSupported,
						Supported: round%3 != 0, LatencyMs: round - 20, TestedAt: round * 100, SortOrder: 1,
					})
				}
			}
		}
	}
	for _, modelType := range []string{"text", "image", "audio", "video", "embedding", "invalid", " IMAGE "} {
		for _, endpoint := range []string{"", "/V1/RESPONSES", ChannelModelEndpointChat, ChannelModelEndpointMessages, ChannelModelEndpointImageEdit, ChannelModelEndpointBatches, ChannelModelEndpointRealtime, "invalid"} {
			for round := int64(-1); round <= 2; round++ {
				for index, status := range []string{" supported ", "unsupported", "skipped", "invalid"} {
					rows = append(rows, ChannelTest{
						ChannelId: "c1", Model: "legacy-" + strings.TrimSpace(modelType), Type: modelType, Endpoint: endpoint,
						Round: round, Status: status, Supported: true, LatencyMs: int64(index * 100),
						TestedAt: 1000 - round*100 + int64(index), SortOrder: int64(index + 1),
					})
				}
			}
		}
	}
	rows = append(rows,
		ChannelTest{ChannelId: "c1", Model: "", UpstreamModel: "fallback", Type: "text", Round: 5, TestedAt: 30, SortOrder: 1},
		ChannelTest{ChannelId: "c1", Model: "fallback", Type: "text", Round: 2, TestedAt: 900, SortOrder: 1},
		ChannelTest{ChannelId: "c1", Model: "", Type: "text", TestedAt: 40},
		ChannelTest{ChannelId: "c1", Model: "qwen-image-2.0", Type: "unknown", Endpoint: ChannelModelEndpointImageEdit, Round: 1, Status: ChannelTestStatusSupported, Supported: true, TestedAt: 500},
	)
	if err := db.CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	channelIDs := []string{"c1", "c2"}
	history, err := loadAllChannelTestRowsByChannelIDs(db, channelIDs)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := ListLatestChannelHealthTestsWithDB(db, channelIDs)
	if err != nil {
		t.Fatal(err)
	}
	latestCount := 0
	for channelID, tests := range history {
		want := map[string]ChannelTest{}
		for _, row := range NormalizeChannelTestRows(tests) {
			key := row.Model + "::" + row.Endpoint
			previous, exists := want[key]
			if exists && (previous.Round > row.Round || (previous.Round == row.Round && previous.TestedAt >= row.TestedAt)) {
				continue
			}
			row.SortOrder = 0
			want[key] = row
		}
		got := map[string]ChannelTest{}
		for _, row := range latest[channelID] {
			row.SortOrder = 0
			got[row.Model+"::"+row.Endpoint] = row
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("latest results differ from historical normalization for %s\ngot: %+v\nwant: %+v", channelID, got, want)
		}
		latestCount += len(got)
	}
	if latestCount >= len(rows)/10 {
		t.Fatalf("latest query returned %d rows from %d history rows", latestCount, len(rows))
	}

	models := []string{"model-0", "model-1", "legacy-text", "legacy-image", "legacy-audio", "legacy-video", "legacy-embedding", "legacy-invalid", "legacy-IMAGE", "qwen-image-2.0"}
	filtered := []ChannelTest{}
	if err := db.Where("channel_id IN ? AND model IN ?", channelIDs, models).Find(&filtered).Error; err != nil {
		t.Fatal(err)
	}
	want := map[string]ChannelModelTestSummary{}
	channels := map[string]map[string]bool{}
	for _, row := range NormalizeChannelTestRows(filtered) {
		summary := want[row.Model]
		summary.Model = row.Model
		if channels[row.Model] == nil {
			channels[row.Model] = map[string]bool{}
		}
		channels[row.Model][row.ChannelId] = true
		summary.TestedChannelCount = len(channels[row.Model])
		summary.TestedEndpointCount++
		if row.Status == ChannelTestStatusSupported && row.Supported {
			summary.SupportedCount++
		}
		if row.Status == ChannelTestStatusUnsupported {
			summary.UnsupportedCount++
		}
		if row.TestedAt > summary.LastTestedAt {
			summary.LastTestedAt = row.TestedAt
		}
		if row.LatencyMs > 0 {
			summary.LatencyTotal += row.LatencyMs
			summary.LatencyCount++
		}
		want[row.Model] = summary
	}
	summaries, err := LoadChannelModelTestSummariesWithDB(db, channelIDs, models)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ChannelModelTestSummary{}
	for _, summary := range summaries {
		got[summary.Model] = summary
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("summary differs from historical normalization\ngot: %+v\nwant: %+v", got, want)
	}
	t.Logf("history=%d latest=%d model summaries=%d", len(rows), latestCount, len(summaries))
}

func TestChannelTestHealthQueriesWithEmptySelection(t *testing.T) {
	db := newChannelTestResultLatestTestDB(t)
	latest, err := ListLatestChannelHealthTestsWithDB(db, nil)
	if err != nil || len(latest) != 0 {
		t.Fatalf("empty latest query: %v, %v", latest, err)
	}
	for _, selection := range []struct{ channels, models []string }{
		{nil, []string{"model"}}, {[]string{"c1"}, nil}, {[]string{"c1"}, []string{"model"}},
	} {
		summaries, err := LoadChannelModelTestSummariesWithDB(db, selection.channels, selection.models)
		if err != nil || len(summaries) != 0 {
			t.Fatalf("empty summary query: %v, %v", summaries, err)
		}
	}
	if _, err := LoadChannelModelTestSummariesWithDB(nil, []string{"c1"}, []string{"model"}); err == nil {
		t.Fatal("nil database must return an error")
	}
}
