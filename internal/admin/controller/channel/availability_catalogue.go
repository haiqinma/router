package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yeying-community/router/internal/admin/model"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
)

// Follow opaque cursors against the configured URL only. Partial reads cannot
// establish absence, including a failed later page or a repeating cursor.
func fetchChannelModelsForAvailability(protocol, key, baseURL string, doRequest func(*http.Request) (*http.Response, error)) ([]model.ChannelModel, error) {
	protocol = relaychannel.NormalizeProtocolName(protocol)
	switch protocol {
	case "openai", "anthropic", "gemini", "ali", "deepseek", "minimax":
	default:
		return nil, fmt.Errorf("unknown catalogue coverage for %s", protocol)
	}
	if strings.TrimSpace(baseURL) == "" || strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("missing catalogue credentials or base URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolveModelsURL(baseURL, protocol), nil)
	if err != nil {
		return nil, err
	}
	setModelsRequestHeaders(req, protocol, key)
	var rows []model.ChannelModel
	seen := make(map[string]bool)
	for page := 0; page < 100; page++ {
		resp, err := doRequest(req)
		if err != nil {
			return nil, err
		}
		var data struct {
			Data          []struct{ ID string }   `json:"data"`
			Models        []struct{ Name string } `json:"models"`
			NextPageToken string                  `json:"nextPageToken"`
			HasMore       bool                    `json:"has_more"`
			LastID        string                  `json:"last_id"`
			Error         json.RawMessage         `json:"error"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
		resp.Body.Close()
		if err != nil || len(body) > 8<<20 || resp.StatusCode != http.StatusOK || json.Unmarshal(body, &data) != nil || (len(data.Error) > 0 && string(data.Error) != "null") {
			return nil, fmt.Errorf("incomplete upstream catalogue (HTTP %d)", resp.StatusCode)
		}
		if protocol == "gemini" {
			if data.Models == nil {
				return nil, fmt.Errorf("invalid Gemini catalogue page")
			}
			for _, m := range data.Models {
				id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
				if id == "" {
					return nil, fmt.Errorf("empty catalogue model")
				}
				rows = append(rows, model.ChannelModel{Model: id})
			}
		} else {
			if data.Data == nil {
				return nil, fmt.Errorf("missing catalogue data")
			}
			for _, m := range data.Data {
				id := strings.TrimSpace(m.ID)
				if id == "" {
					return nil, fmt.Errorf("empty catalogue model")
				}
				rows = append(rows, model.ChannelModel{Model: id})
			}
		}
		param, cursor := "", ""
		switch {
		case data.NextPageToken != "" && protocol == "gemini":
			param, cursor = "pageToken", data.NextPageToken
		case data.HasMore && protocol == "anthropic" && data.LastID != "":
			param, cursor = "after_id", data.LastID
		case data.HasMore || data.NextPageToken != "" || resp.Header.Get("Link") != "":
			return nil, fmt.Errorf("unsupported catalogue pagination")
		default:
			return rows, nil
		}
		if seen[cursor] {
			return nil, fmt.Errorf("repeated catalogue cursor")
		}
		seen[cursor] = true
		query := req.URL.Query()
		query.Set(param, cursor)
		req.URL.RawQuery = query.Encode()
	}
	return nil, fmt.Errorf("catalogue pagination limit exceeded")
}
