package anthropic

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/model"
)

func copyResponseHeaders(target *gin.Context, source http.Header) {
	for key, values := range source {
		if len(values) == 0 {
			continue
		}
		if shouldSkipUpstreamResponseHeader(key) {
			continue
		}
		for _, value := range values {
			target.Writer.Header().Add(key, value)
		}
	}
}

func shouldSkipUpstreamResponseHeader(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return true
	}
	if strings.HasPrefix(normalized, "access-control-") {
		return true
	}
	switch normalized {
	case "connection", "content-length", "transfer-encoding":
		return true
	default:
		return false
	}
}

func relayMessagesResponse(c *gin.Context, resp *http.Response) (*model.Usage, *model.ErrorWithStatusCode) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return nil, openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}

	copyResponseHeaders(c, resp.Header)
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(responseBody); err != nil {
		return nil, openai.ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}

	var claudeResponse Response
	if err := json.Unmarshal(responseBody, &claudeResponse); err != nil {
		return nil, openai.ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusInternalServerError)
	}
	usage := ClaudeUsageToOpenAIUsage(claudeResponse.Usage)
	return &usage, nil
}

func relayMessagesStreamResponse(c *gin.Context, resp *http.Response, modelNames ...string) (*model.Usage, *model.ErrorWithStatusCode) {
	defer resp.Body.Close()
	modelName := ""
	if len(modelNames) > 0 {
		modelName = modelNames[0]
	}
	copyResponseHeaders(c, resp.Header)
	common.SetEventStreamHeaders(c)
	c.Writer.WriteHeader(resp.StatusCode)
	var claudeUsage Usage
	eventLines := make([]string, 0, 4)
	flushEvent := func() error {
		if len(eventLines) == 0 {
			return nil
		}
		lines := append([]string(nil), eventLines...)
		eventLines = eventLines[:0]
		event, data := common.ParseSSEEvent(lines)
		var claudeResponse StreamResponse
		if err := json.Unmarshal([]byte(data), &claudeResponse); err == nil {
			if claudeResponse.Message != nil {
				accumulateClaudeUsage(&claudeUsage, claudeResponse.Message.Usage)
			}
			if claudeResponse.Usage != nil {
				accumulateClaudeUsage(&claudeUsage, *claudeResponse.Usage)
			}
		}
		return openai.WriteThrottledSSEEvent(c, lines, event, modelName)
	}
	scanner := newAnthropicStreamScanner(resp.Body)
	for !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) && scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flushEvent(); err != nil {
				return nil, openai.ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
			}
			continue
		}
		eventLines = append(eventLines, line)
	}
	if !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) {
		if err := flushEvent(); err != nil {
			return nil, openai.ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return nil, openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}
	usage := ClaudeUsageToOpenAIUsage(claudeUsage)
	return &usage, nil
}

// accumulateClaudeUsage 按字段取最大值合并流式用量:input_tokens 与缓存量出现在
// message_start,output_tokens 的最终值出现在 message_delta,各字段取 max 即可覆盖。
func accumulateClaudeUsage(acc *Usage, u Usage) {
	if u.InputTokens > acc.InputTokens {
		acc.InputTokens = u.InputTokens
	}
	if u.OutputTokens > acc.OutputTokens {
		acc.OutputTokens = u.OutputTokens
	}
	if u.CacheReadInputTokens > acc.CacheReadInputTokens {
		acc.CacheReadInputTokens = u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens > acc.CacheCreationInputTokens {
		acc.CacheCreationInputTokens = u.CacheCreationInputTokens
	}
}
