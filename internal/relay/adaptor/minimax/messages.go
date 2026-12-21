package minimax

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
)

// MiniMax can revise each Messages usage field in message_delta. Pointers
// distinguish an omitted field from an explicit zero in the final event.
type messagesUsage struct {
	InputTokens         *int `json:"input_tokens"`
	OutputTokens        *int `json:"output_tokens"`
	CacheReadTokens     *int `json:"cache_read_input_tokens"`
	CacheCreationTokens *int `json:"cache_creation_input_tokens"`
}

func (u *messagesUsage) apply(next *messagesUsage) {
	if next == nil {
		return
	}
	if next.InputTokens != nil {
		u.InputTokens = next.InputTokens
	}
	if next.OutputTokens != nil {
		u.OutputTokens = next.OutputTokens
	}
	if next.CacheReadTokens != nil {
		u.CacheReadTokens = next.CacheReadTokens
	}
	if next.CacheCreationTokens != nil {
		u.CacheCreationTokens = next.CacheCreationTokens
	}
}

func (u messagesUsage) normalized() *model.Usage {
	value := func(p *int) int {
		if p == nil || *p < 0 {
			return 0
		}
		return *p
	}
	read, write := value(u.CacheReadTokens), value(u.CacheCreationTokens)
	result := &model.Usage{
		PromptTokens:     value(u.InputTokens) + read + write,
		CompletionTokens: value(u.OutputTokens),
	}
	result.TotalTokens = result.PromptTokens + result.CompletionTokens
	if read > 0 || write > 0 {
		result.PromptTokensDetails = &model.PromptTokensDetails{CacheReadTokens: read, CacheCreationTokens: write}
	}
	return result
}

func copyResponseHeaders(c *gin.Context, headers http.Header) {
	for key, values := range headers {
		switch strings.ToLower(key) {
		case "connection", "content-length", "transfer-encoding":
			continue
		}
		if strings.HasPrefix(strings.ToLower(key), "access-control-") {
			continue
		}
		for _, value := range values {
			c.Writer.Header().Add(key, value)
		}
	}
}

func relayMessagesResponse(c *gin.Context, resp *http.Response, m *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	if !m.IsStream {
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
		}
		if upstreamErr := parseUpstreamError(raw); upstreamErr != nil {
			return nil, upstreamErr
		}
		var envelope struct {
			Usage *messagesUsage `json:"usage"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, openai.ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusBadGateway)
		}
		copyResponseHeaders(c, resp.Header)
		c.Status(resp.StatusCode)
		if _, err := c.Writer.Write(raw); err != nil {
			return nil, openai.ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError)
		}
		if envelope.Usage == nil {
			return nil, nil
		}
		return envelope.Usage.normalized(), nil
	}
	var usage messagesUsage
	err := relayStream(c, resp, m, func(_ string, data string) *model.ErrorWithStatusCode {
		if upstreamErr := parseUpstreamError([]byte(data)); upstreamErr != nil {
			return upstreamErr
		}
		var envelope struct {
			Usage   *messagesUsage `json:"usage"`
			Message struct {
				Usage *messagesUsage `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(data), &envelope) == nil {
			usage.apply(envelope.Message.Usage)
			usage.apply(envelope.Usage)
		}
		return nil
	})
	return usage.normalized(), err
}
