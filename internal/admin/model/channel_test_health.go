package model

import (
	"fmt"

	"gorm.io/gorm"
)

// Match NormalizeChannelTestRows before ranking, including historical rows with
// empty model names, negative rounds, mixed case, or default endpoints.
func normalizedChannelTestQuery(db *gorm.DB, channelIDs []string) *gorm.DB {
	return db.Table(ChannelTestsTableName).Where("channel_id IN ?", channelIDs).Select(`*,
		TRIM(channel_id) AS normalized_channel,
		COALESCE(NULLIF(TRIM(model), ''), TRIM(upstream_model), '') AS normalized_model,
		CASE WHEN round < 0 THEN 0 ELSE round END AS normalized_round,
		CASE LOWER(TRIM(type))
			WHEN 'image' THEN CASE LOWER(TRIM(endpoint))
				WHEN '/v1/responses' THEN '/v1/responses'
				WHEN '/v1/batches' THEN '/v1/batches'
				WHEN '/v1/images/edits' THEN '/v1/images/edits'
				ELSE '/v1/images/generations' END
			WHEN 'audio' THEN CASE LOWER(TRIM(endpoint))
				WHEN '/v1/realtime' THEN '/v1/realtime'
				ELSE '/v1/audio/speech' END
			WHEN 'video' THEN '/v1/videos'
			WHEN 'embedding' THEN '/v1/embeddings'
			ELSE CASE LOWER(TRIM(endpoint))
				WHEN '/v1/chat/completions' THEN '/v1/chat/completions'
				WHEN '/v1/messages' THEN '/v1/messages'
				ELSE '/v1/responses' END
		END AS normalized_endpoint`)
}

// ListLatestChannelHealthTestsWithDB returns the probe fields used to compute channel health.
func ListLatestChannelHealthTestsWithDB(db *gorm.DB, channelIDs []string) (map[string][]ChannelTest, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	rowsByChannelID := make(map[string][]ChannelTest)
	ids := normalizeTrimmedValuesPreserveOrder(channelIDs)
	if len(ids) == 0 {
		return rowsByChannelID, nil
	}
	base := normalizedChannelTestQuery(db, ids)
	ranked := db.Table("(?) AS normalized_tests", base).Select(`
		channel_id, model, upstream_model, round, type, endpoint, status, supported, latency_ms, tested_at, sort_order,
		ROW_NUMBER() OVER (
			PARTITION BY normalized_channel, normalized_model, normalized_endpoint, LOWER(TRIM(type))
			ORDER BY normalized_round DESC, COALESCE(tested_at, 0) DESC, sort_order DESC, endpoint DESC
		) AS test_rank`)
	rows := make([]ChannelTest, 0)
	if err := db.Table("(?) AS ranked_tests", ranked).
		Select("channel_id, model, upstream_model, round, type, endpoint, status, supported, latency_ms, tested_at, sort_order").
		Where("test_rank = 1").
		Order("channel_id asc, model asc, round desc, tested_at desc, sort_order asc, endpoint asc").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	// An older row may have an unset model type. Apply the same normalization
	// as the historical reader before comparing results across stored types.
	latest := make(map[[3]string]ChannelTest, len(rows))
	for _, row := range NormalizeChannelTestRows(NormalizeChannelTestRows(rows)) {
		key := [3]string{row.ChannelId, row.Model, row.Endpoint}
		if existing, ok := latest[key]; ok && (existing.Round > row.Round ||
			(existing.Round == row.Round && existing.TestedAt >= row.TestedAt)) {
			continue
		}
		latest[key] = row
	}
	for _, row := range latest {
		rowsByChannelID[row.ChannelId] = append(rowsByChannelID[row.ChannelId], row)
	}

	return rowsByChannelID, nil
}

type ChannelModelTestSummary struct {
	Model               string
	TestedChannelCount  int
	TestedEndpointCount int
	SupportedCount      int
	UnsupportedCount    int
	LastTestedAt        int64
	LatencyTotal        int64
	LatencyCount        int64
}

// LoadChannelModelTestSummariesWithDB keeps the historical-round statistics used
// by the model dashboard, returning one summary per model instead of test history.
func LoadChannelModelTestSummariesWithDB(db *gorm.DB, channelIDs []string, modelNames []string) ([]ChannelModelTestSummary, error) {
	if db == nil {
		return nil, fmt.Errorf("database handle is nil")
	}
	result := make([]ChannelModelTestSummary, 0)
	ids := normalizeTrimmedValuesPreserveOrder(channelIDs)
	if len(ids) == 0 || len(modelNames) == 0 {
		return result, nil
	}
	base := normalizedChannelTestQuery(db, ids).Where("model IN ?", modelNames)
	ranked := db.Table("(?) AS normalized_tests", base).Select(`
		normalized_channel, normalized_model, status, supported, tested_at, latency_ms,
		ROW_NUMBER() OVER (
			PARTITION BY normalized_channel, normalized_model, normalized_round, normalized_endpoint
			ORDER BY COALESCE(tested_at, 0) DESC, sort_order DESC, endpoint DESC
		) AS test_rank`)
	err := db.Table("(?) AS ranked_tests", ranked).
		Where("test_rank = 1 AND normalized_channel <> '' AND normalized_model <> ''").
		Select(`normalized_model AS model,
			COUNT(DISTINCT normalized_channel) AS tested_channel_count,
			COUNT(*) AS tested_endpoint_count,
			SUM(CASE WHEN LOWER(TRIM(status)) = 'supported' AND supported = ? THEN 1 ELSE 0 END) AS supported_count,
			SUM(CASE WHEN COALESCE(LOWER(TRIM(status)), '') NOT IN ('supported', 'skipped') THEN 1 ELSE 0 END) AS unsupported_count,
			MAX(CASE WHEN tested_at > 0 THEN tested_at ELSE 0 END) AS last_tested_at,
			SUM(CASE WHEN latency_ms > 0 THEN latency_ms ELSE 0 END) AS latency_total,
			SUM(CASE WHEN latency_ms > 0 THEN 1 ELSE 0 END) AS latency_count`, true).
		Group("normalized_model").Scan(&result).Error
	return result, err
}
