package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
	channelsvc "github.com/yeying-community/router/internal/admin/service/channel"
	"gorm.io/gorm"
)

type billingServiceReportRequest struct {
	ChannelID   string            `json:"channel_id,omitempty"`
	Adapter     string            `json:"adapter"`
	Credentials map[string]string `json:"credentials,omitempty"`
	ReportType  string            `json:"report_type"`
	StartTime   int64             `json:"start_time"`
	EndTime     int64             `json:"end_time"`
	BucketWidth string            `json:"bucket_width"`
	GroupBy     []string          `json:"group_by,omitempty"`
	Cursor      string            `json:"cursor,omitempty"`
}

type billingServiceReportBucket struct {
	BucketID         string            `json:"bucket_id"`
	StartTime        time.Time         `json:"start_time"`
	EndTime          time.Time         `json:"end_time"`
	Dimensions       map[string]string `json:"dimensions,omitempty"`
	Requests         int64             `json:"requests"`
	InputTokens      int64             `json:"input_tokens"`
	OutputTokens     int64             `json:"output_tokens"`
	CacheReadTokens  int64             `json:"cache_read_tokens"`
	CacheWriteTokens int64             `json:"cache_write_tokens"`
	Cost             *float64          `json:"cost"`
	Currency         string            `json:"currency,omitempty"`
	Metadata         map[string]any    `json:"metadata,omitempty"`
}

type billingServiceReportPage struct {
	ChannelID   string                       `json:"channel_id,omitempty"`
	Adapter     string                       `json:"adapter"`
	ReportType  string                       `json:"report_type"`
	Granularity string                       `json:"granularity"`
	Buckets     []billingServiceReportBucket `json:"buckets"`
	NextCursor  string                       `json:"next_cursor,omitempty"`
	HasMore     bool                         `json:"has_more"`
	FetchedAt   time.Time                    `json:"fetched_at"`
}

type billingServiceReportResponse struct {
	Data  billingServiceReportPage `json:"data"`
	Error *billingServiceError     `json:"error,omitempty"`
}

func fetchBillingReport(ctx context.Context, req billingServiceReportRequest) (billingServiceReportPage, error) {
	base := strings.TrimRight(strings.TrimSpace(config.BillingServiceBaseURL), "/")
	if base == "" {
		return billingServiceReportPage{}, fmt.Errorf("Billing 服务未配置")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return billingServiceReportPage{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/internal/billing:report", strings.NewReader(string(body)))
	if err != nil {
		return billingServiceReportPage{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if key := strings.TrimSpace(config.BillingServiceAPIKey); key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: 35 * time.Second}).Do(request)
	if err != nil {
		return billingServiceReportPage{}, err
	}
	defer resp.Body.Close()
	decoded := billingServiceReportResponse{}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&decoded); err != nil {
		return billingServiceReportPage{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decoded.Error != nil {
			return billingServiceReportPage{}, fmt.Errorf("Billing 服务返回 %s: %s", decoded.Error.Code, decoded.Error.Message)
		}
		return billingServiceReportPage{}, fmt.Errorf("Billing 服务返回 HTTP %d", resp.StatusCode)
	}
	if decoded.Data.Granularity != "aggregate" {
		return billingServiceReportPage{}, fmt.Errorf("Billing 返回了非 aggregate 报表数据")
	}
	if decoded.Data.Adapter != req.Adapter || decoded.Data.ReportType != req.ReportType || decoded.Data.ChannelID != req.ChannelID {
		return billingServiceReportPage{}, fmt.Errorf("Billing 报表与请求的渠道、adapter 或类型不匹配")
	}
	if decoded.Data.HasMore && strings.TrimSpace(decoded.Data.NextCursor) == "" {
		return billingServiceReportPage{}, fmt.Errorf("Billing 报表分页缺少 next_cursor")
	}
	for _, bucket := range decoded.Data.Buckets {
		if strings.TrimSpace(bucket.BucketID) == "" || len(bucket.BucketID) > 80 || bucket.StartTime.Unix() < req.StartTime || bucket.EndTime.Unix() > req.EndTime || !bucket.EndTime.After(bucket.StartTime) {
			return billingServiceReportPage{}, fmt.Errorf("Billing 报表时间桶标识或时间范围无效")
		}
		if bucket.Requests < 0 || bucket.InputTokens < 0 || bucket.OutputTokens < 0 || bucket.CacheReadTokens < 0 || bucket.CacheWriteTokens < 0 {
			return billingServiceReportPage{}, fmt.Errorf("Billing 报表用量无效")
		}
		if req.ReportType == "cost" && (bucket.Cost == nil || math.IsNaN(*bucket.Cost) || math.IsInf(*bucket.Cost, 0) || strings.TrimSpace(bucket.Currency) == "") {
			return billingServiceReportPage{}, fmt.Errorf("Billing 成本报表缺少有效金额或币种")
		}
	}
	return decoded.Data, nil
}

func sameStringValues(left, right []string) bool {
	left = append([]string(nil), left...)
	right = append([]string(nil), right...)
	sort.Strings(left)
	sort.Strings(right)
	return strings.Join(left, "\x00") == strings.Join(right, "\x00")
}

func syncChannelProviderUsageReport(ctx context.Context, channelID, reportType string, requestedStart, requestedEnd int64, bucketWidth string, groupBy []string) (map[string]any, error) {
	channel, err := channelsvc.GetByID(channelID)
	if err != nil {
		return nil, channelProviderUsageError(http.StatusNotFound, err)
	}
	profile, err := model.GetChannelBillingProfileByChannelIDWithDB(model.DB, channel.Id)
	if err != nil {
		return nil, channelProviderUsageError(http.StatusBadRequest, err)
	}
	query, err := buildBillingServiceQuery(ctx, channel, profile)
	if err != nil {
		return nil, channelProviderUsageError(http.StatusBadRequest, err)
	}
	var result map[string]any
	var syncErr error
	err = model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var acquired bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(719884, hashtext(?))", channelID+"/"+query.Adapter+"/"+reportType).Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			return channelProviderUsageError(http.StatusConflict, fmt.Errorf("当前渠道报表正在同步，请稍后重试"))
		}
		result, syncErr = syncChannelProviderReportPage(ctx, tx, query, reportType, requestedStart, requestedEnd, bucketWidth, groupBy)
		var upstreamErr *channelProviderUsageSyncError
		if errors.As(syncErr, &upstreamErr) && upstreamErr.status == http.StatusBadGateway {
			return nil // Commit the recorded upstream failure, preserving the cursor.
		}
		return syncErr
	})
	if err != nil {
		return nil, err
	}
	return result, syncErr
}

func syncChannelProviderReportPage(ctx context.Context, db *gorm.DB, query billingServiceQueryRequest, reportType string, requestedStart, requestedEnd int64, bucketWidth string, groupBy []string) (map[string]any, error) {
	state, stateErr := model.GetChannelProviderUsageReportSyncStateWithDB(db, query.ChannelID, query.Adapter, reportType)
	if stateErr != nil && !errors.Is(stateErr, gorm.ErrRecordNotFound) {
		return nil, channelProviderUsageError(http.StatusInternalServerError, stateErr)
	}
	if state.Cursor != "" {
		if requestedStart > 0 && requestedStart != state.WindowStartAt || requestedEnd > 0 && requestedEnd != state.WindowEndAt || bucketWidth != "" && bucketWidth != state.BucketWidth {
			return nil, channelProviderUsageError(http.StatusConflict, fmt.Errorf("当前报表窗口还有未完成分页，请使用原时间范围继续"))
		}
		requestedStart, requestedEnd, bucketWidth = state.WindowStartAt, state.WindowEndAt, state.BucketWidth
		storedGroupBy := []string{}
		if state.GroupBy != "" {
			_ = json.Unmarshal([]byte(state.GroupBy), &storedGroupBy)
		}
		if len(groupBy) > 0 && !sameStringValues(groupBy, storedGroupBy) {
			return nil, channelProviderUsageError(http.StatusConflict, fmt.Errorf("当前报表窗口还有未完成分页，请使用原分组维度继续"))
		}
		groupBy = storedGroupBy
	} else {
		if reportType != "usage" && reportType != "cost" {
			return nil, channelProviderUsageError(http.StatusBadRequest, fmt.Errorf("report_type 必须是 usage 或 cost"))
		}
		if requestedStart <= 0 || requestedEnd <= requestedStart {
			return nil, channelProviderUsageError(http.StatusBadRequest, fmt.Errorf("start_at 和 end_at 必须是有效的 Unix 时间窗口"))
		}
		if bucketWidth == "" {
			bucketWidth = "1h"
			if reportType == "cost" {
				bucketWidth = "1d"
			}
		}
		if len(groupBy) == 0 {
			groupBy = []string{"model"}
			if reportType == "cost" && query.Adapter == "openai" {
				groupBy = []string{"line_item"}
			}
		}
		groupBytes, _ := json.Marshal(groupBy)
		state = model.ChannelProviderUsageReportSyncState{ChannelId: query.ChannelID, Adapter: query.Adapter, ReportType: reportType, WindowStartAt: requestedStart, WindowEndAt: requestedEnd, BucketWidth: bucketWidth, GroupBy: string(groupBytes)}
	}
	page, err := fetchBillingReport(ctx, billingServiceReportRequest{ChannelID: query.ChannelID, Adapter: query.Adapter, Credentials: query.Credentials, ReportType: reportType, StartTime: requestedStart, EndTime: requestedEnd, BucketWidth: bucketWidth, GroupBy: groupBy, Cursor: state.Cursor})
	if err != nil {
		state.LastError = err.Error()
		state.ConsecutiveFailures++
		state.UpdatedAt = time.Now().Unix()
		if saveErr := model.SaveChannelProviderUsageReportSyncStateWithDB(db, state); saveErr != nil {
			return nil, channelProviderUsageError(http.StatusInternalServerError, saveErr)
		}
		return nil, channelProviderUsageError(http.StatusBadGateway, err)
	}
	now := time.Now().Unix()
	for _, item := range page.Buckets {
		dimensions, _ := json.Marshal(item.Dimensions)
		metadata, _ := json.Marshal(item.Metadata)
		err = model.UpsertChannelProviderUsageReportBucketWithDB(db, model.ChannelProviderUsageReportBucket{
			ChannelId: query.ChannelID, Adapter: query.Adapter, ReportType: reportType, BucketId: item.BucketID,
			BucketStartAt: item.StartTime.Unix(), BucketEndAt: item.EndTime.Unix(), Dimensions: string(dimensions),
			Requests: item.Requests, InputTokens: item.InputTokens, OutputTokens: item.OutputTokens,
			CacheReadTokens: item.CacheReadTokens, CacheWriteTokens: item.CacheWriteTokens, CostAmount: item.Cost,
			Currency: item.Currency, Metadata: string(metadata), FetchedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return nil, channelProviderUsageError(http.StatusInternalServerError, err)
		}
	}
	state.Cursor = page.NextCursor
	state.LastSuccessAt = now
	state.LastError = ""
	state.ConsecutiveFailures = 0
	state.UpdatedAt = now
	if !page.HasMore {
		state.Cursor = ""
	}
	if err := model.SaveChannelProviderUsageReportSyncStateWithDB(db, state); err != nil {
		return nil, channelProviderUsageError(http.StatusInternalServerError, err)
	}
	return map[string]any{"channel_id": query.ChannelID, "adapter": query.Adapter, "report_type": reportType, "fetched": len(page.Buckets), "window_start_at": requestedStart, "window_end_at": requestedEnd, "has_more": page.HasMore}, nil
}

func SyncChannelProviderUsageReport(c *gin.Context) {
	startAt, _ := strconv.ParseInt(strings.TrimSpace(c.Query("start_at")), 10, 64)
	endAt, _ := strconv.ParseInt(strings.TrimSpace(c.Query("end_at")), 10, 64)
	groupBy := c.QueryArray("group_by")
	result, err := syncChannelProviderUsageReport(c.Request.Context(), c.Param("id"), strings.TrimSpace(c.Query("report_type")), startAt, endAt, strings.TrimSpace(c.Query("bucket_width")), groupBy)
	if err != nil {
		status := http.StatusInternalServerError
		var syncErr *channelProviderUsageSyncError
		if errors.As(err, &syncErr) && syncErr.status > 0 {
			status = syncErr.status
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func GetChannelProviderUsageReport(c *gin.Context) {
	startAt, _ := strconv.ParseInt(strings.TrimSpace(c.Query("start_at")), 10, 64)
	endAt, _ := strconv.ParseInt(strings.TrimSpace(c.Query("end_at")), 10, 64)
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "500"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	rows, err := model.ListChannelProviderUsageReportBucketsWithDB(model.DB, c.Param("id"), strings.TrimSpace(c.Query("adapter")), strings.TrimSpace(c.Query("report_type")), startAt, endAt, limit, offset)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

type providerUsageReportReconciliationItem struct {
	BucketID             string            `json:"bucket_id"`
	BucketStartAt        int64             `json:"bucket_start_at"`
	BucketEndAt          int64             `json:"bucket_end_at"`
	Dimensions           map[string]string `json:"dimensions"`
	Comparable           bool              `json:"comparable"`
	Reason               string            `json:"reason,omitempty"`
	ProviderRequests     int64             `json:"provider_requests"`
	RouterRequests       int64             `json:"router_requests"`
	RequestDelta         int64             `json:"request_delta"`
	ProviderInputTokens  int64             `json:"provider_input_tokens"`
	RouterInputTokens    int64             `json:"router_input_tokens"`
	InputTokenDelta      int64             `json:"input_token_delta"`
	ProviderOutputTokens int64             `json:"provider_output_tokens"`
	RouterOutputTokens   int64             `json:"router_output_tokens"`
	OutputTokenDelta     int64             `json:"output_token_delta"`
}

func GetChannelProviderUsageReportReconciliation(c *gin.Context) {
	if strings.TrimSpace(c.DefaultQuery("report_type", "usage")) != "usage" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "聚合用量对账仅支持 report_type=usage"})
		return
	}
	channelID := strings.TrimSpace(c.Param("id"))
	if _, err := channelsvc.GetByID(channelID); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "渠道不存在"})
		return
	}
	endAt, err := parseReconciliationUnixQuery(c, "end_at", time.Now().Unix())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "end_at 必须是 Unix 时间戳"})
		return
	}
	startAt, err := parseReconciliationUnixQuery(c, "start_at", endAt-24*60*60)
	if err != nil || startAt >= endAt {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "start_at 必须早于 end_at"})
		return
	}
	limit, err := parseReconciliationUnixQuery(c, "limit", 1000)
	if err != nil || limit <= 0 || limit > 5000 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "limit 必须在 1 到 5000 之间"})
		return
	}
	adapter := strings.TrimSpace(c.Query("adapter"))
	if adapter == "" {
		if profile, profileErr := model.GetChannelBillingProfileByChannelIDWithDB(model.DB, channelID); profileErr == nil {
			adapter = resolveBillingServiceAdapter(profile)
		}
	}
	buckets, err := model.ListChannelProviderUsageReportBucketsWithDB(model.DB, channelID, adapter, "usage", startAt, endAt, int(limit), 0)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	logDB := model.LOG_DB
	if logDB == nil {
		logDB = model.DB
	}
	logs, err := model.ListChannelConsumeLogsForUsageReconciliationWithDB(logDB, channelID, startAt, endAt, "", int(limit))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	items := make([]providerUsageReportReconciliationItem, 0, len(buckets))
	for _, bucket := range buckets {
		item := providerUsageReportReconciliationItem{BucketID: bucket.BucketId, BucketStartAt: bucket.BucketStartAt, BucketEndAt: bucket.BucketEndAt, ProviderRequests: bucket.Requests, ProviderInputTokens: bucket.InputTokens, ProviderOutputTokens: bucket.OutputTokens}
		_ = json.Unmarshal([]byte(bucket.Dimensions), &item.Dimensions)
		if item.Dimensions == nil {
			item.Dimensions = map[string]string{}
		}
		if bucket.Adapter == "openai" || bucket.Adapter == "anthropic" {
			item.Reason = "组织级报表尚未建立与当前渠道的独占范围映射，需先核对组织内其他渠道及平台外调用"
			items = append(items, item)
			continue
		}
		if len(logs) >= int(limit) {
			item.Reason = "本地请求日志达到查询上限，请缩小时间范围后重新对账"
			items = append(items, item)
			continue
		}
		if bucket.BucketEndAt > endAt {
			item.Reason = "查询范围未覆盖完整时间桶，请使用完整时间范围重新对账"
			items = append(items, item)
			continue
		}
		if len(item.Dimensions) > 1 || len(item.Dimensions) == 1 && item.Dimensions["model"] == "" {
			item.Reason = "Router 请求日志不能按该 provider dimension 归组"
			items = append(items, item)
			continue
		}
		item.Comparable = true
		for _, log := range logs {
			if log.CreatedAt < bucket.BucketStartAt || log.CreatedAt >= bucket.BucketEndAt {
				continue
			}
			actualModel := log.ActualModelName
			if actualModel == "" {
				actualModel = log.ModelName
			}
			if modelName := item.Dimensions["model"]; modelName != "" && modelName != actualModel {
				continue
			}
			item.RouterRequests++
			item.RouterInputTokens += int64(log.PromptTokens)
			item.RouterOutputTokens += int64(log.CompletionTokens)
		}
		item.RequestDelta = item.ProviderRequests - item.RouterRequests
		item.InputTokenDelta = item.ProviderInputTokens - item.RouterInputTokens
		item.OutputTokenDelta = item.ProviderOutputTokens - item.RouterOutputTokens
		items = append(items, item)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"channel_id": channelID, "adapter": adapter, "report_type": "usage", "window_start_at": startAt, "window_end_at": endAt, "router_log_count": len(logs), "router_logs_may_be_truncated": len(logs) >= int(limit), "bucket_count": len(items), "items": items}})
}

func GetChannelProviderUsageReportSyncState(c *gin.Context) {
	adapter := strings.TrimSpace(c.Query("adapter"))
	reportType := strings.TrimSpace(c.Query("report_type"))
	state, err := model.GetChannelProviderUsageReportSyncStateWithDB(model.DB, c.Param("id"), adapter, reportType)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"channel_id": c.Param("id"), "adapter": adapter, "report_type": reportType, "cursor_present": false}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"channel_id": state.ChannelId, "adapter": state.Adapter, "report_type": state.ReportType, "cursor_present": state.Cursor != "", "window_start_at": state.WindowStartAt, "window_end_at": state.WindowEndAt, "last_success_at": state.LastSuccessAt, "last_error": state.LastError, "consecutive_failures": state.ConsecutiveFailures, "updated_at": state.UpdatedAt}})
}
