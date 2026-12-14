package responsestate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/logger"
)

const (
	defaultResponseRouteTTL = 6 * time.Hour
	responseRouteKeyPrefix  = "responses_route:"
)

type RequestState struct {
	PreviousResponseID string
	HasToolOutput      bool
	ItemIDs            []string
}

func AnalyzeRequestBody(raw []byte) RequestState {
	state := RequestState{}
	if len(raw) == 0 {
		return state
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return state
	}
	if root, ok := payload.(map[string]any); ok {
		state.PreviousResponseID = strings.TrimSpace(asString(root["previous_response_id"]))
	}
	state.ItemIDs = extractInputItemIDs(payload)
	state.HasToolOutput = containsFunctionCallOutput(payload)
	return state
}

func IsStatefulRequestBody(raw []byte) bool {
	state := AnalyzeRequestBody(raw)
	return state.PreviousResponseID != "" || state.HasToolOutput
}

func ExtractResponseID(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	payload := map[string]any{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(asString(payload["id"]))
}

func ExtractResponseItemIDs(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	return extractResponseItemIDs(payload)
}

func extractInputItemIDs(value any) []string {
	return extractIDsFromInput(value)
}

func extractIDsFromInput(value any) []string {
	result := make([]string, 0)
	var walk func(any)
	walk = func(current any) {
		switch typed := current.(type) {
		case map[string]any:
			if id := strings.TrimSpace(asString(typed["id"])); id != "" {
				if itemType := strings.TrimSpace(asString(typed["type"])); itemType != "" && itemType != "response" {
					result = appendUnique(result, id)
				}
			}
			for key, child := range typed {
				if key != "id" {
					walk(child)
				}
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
	return result
}

func extractResponseItemIDs(value any) []string {
	result := make([]string, 0)
	var walk func(any)
	walk = func(current any) {
		switch typed := current.(type) {
		case map[string]any:
			if id := strings.TrimSpace(asString(typed["id"])); id != "" {
				if itemType := strings.TrimSpace(asString(typed["type"])); itemType != "" && itemType != "response" {
					result = appendUnique(result, id)
				}
			}
			for key, child := range typed {
				if key != "id" {
					walk(child)
				}
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
	return result
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func StoreRoute(responseID string, channelID string) {
	normalizedResponseID := strings.TrimSpace(responseID)
	normalizedChannelID := strings.TrimSpace(channelID)
	if normalizedResponseID == "" || normalizedChannelID == "" {
		return
	}
	if err := common.RedisSet(responseRouteKey(normalizedResponseID), normalizedChannelID, defaultResponseRouteTTL); err != nil {
		logger.SysError("Redis set responses route error: " + err.Error())
	}
}

func StoreRoutes(responseIDs []string, channelID string) {
	for _, responseID := range responseIDs {
		StoreRoute(responseID, channelID)
	}
}

// LookupRoutes resolves the complete set in one snapshot. A missing binding
// and a failure to read Redis have different routing semantics.
func LookupRoutes(ctx context.Context, ids []string) (channel string, conflict bool, err error) {
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			keys = append(keys, responseRouteKey(id))
		}
	}
	if len(keys) == 0 {
		return "", false, nil
	}
	if common.RDB == nil {
		return "", false, errors.New("Redis client unavailable")
	}
	values, err := common.RDB.MGet(ctx, keys...).Result()
	if err != nil {
		return "", false, err
	}
	for _, value := range values {
		id := strings.TrimSpace(asString(value))
		if id == "" {
			continue
		}
		if channel != "" && channel != id {
			return "", true, nil
		}
		channel = id
	}
	return channel, false, nil
}

func responseRouteKey(responseID string) string {
	return responseRouteKeyPrefix + responseID
}

func asString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func containsFunctionCallOutput(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		if strings.EqualFold(strings.TrimSpace(asString(typed["type"])), "function_call_output") {
			return true
		}
		for _, child := range typed {
			if containsFunctionCallOutput(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsFunctionCallOutput(child) {
				return true
			}
		}
	}
	return false
}
