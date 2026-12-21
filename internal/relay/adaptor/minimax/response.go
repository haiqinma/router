package minimax

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
)

func parseUpstreamError(raw []byte) *model.ErrorWithStatusCode {
	var envelope struct {
		Error    *model.Error `json:"error"`
		BaseResp struct {
			Code    int    `json:"status_code"`
			Message string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil
	}
	if envelope.Error != nil && envelope.Error.Message != "" {
		status := http.StatusBadGateway
		switch envelope.Error.Type {
		case "invalid_request_error":
			status = http.StatusBadRequest
		case "authentication_error":
			status = http.StatusUnauthorized
		case "permission_error":
			status = http.StatusForbidden
		case "not_found_error":
			status = http.StatusNotFound
		case "rate_limit_error":
			status = http.StatusTooManyRequests
		case "overloaded_error":
			status = http.StatusServiceUnavailable
		}
		return &model.ErrorWithStatusCode{Error: *envelope.Error, StatusCode: status}
	}
	if envelope.BaseResp.Code == 0 {
		return nil
	}
	status, kind := http.StatusBadGateway, "upstream_error"
	switch envelope.BaseResp.Code {
	case 1001:
		status = http.StatusGatewayTimeout
	case 1002:
		status, kind = http.StatusTooManyRequests, "rate_limit_error"
	case 1004:
		status, kind = http.StatusUnauthorized, "authentication_error"
	case 1008:
		status, kind = http.StatusPaymentRequired, "insufficient_quota"
	case 1027, 1039, 2013:
		status, kind = http.StatusBadRequest, "invalid_request_error"
	}
	message := strings.TrimSpace(envelope.BaseResp.Message)
	if message == "" {
		message = fmt.Sprintf("MiniMax upstream error %d", envelope.BaseResp.Code)
	}
	return &model.ErrorWithStatusCode{Error: model.Error{Type: kind, Message: message, Code: envelope.BaseResp.Code}, StatusCode: status}
}

func relayChatResponse(c *gin.Context, resp *http.Response, m *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	if !m.IsStream {
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
		}
		if upstreamErr := parseUpstreamError(raw); upstreamErr != nil {
			return nil, upstreamErr
		}
		resp.Body = io.NopCloser(strings.NewReader(string(raw)))
		errResponse, usage := openai.Handler(c, resp, m.PromptTokens, m.ActualModelName)
		return usage, errResponse
	}
	var usage *model.Usage
	var text strings.Builder
	err := relayStream(c, resp, m, func(_ string, data string) *model.ErrorWithStatusCode {
		if upstreamErr := parseUpstreamError([]byte(data)); upstreamErr != nil {
			return upstreamErr
		}
		var chunk struct {
			Usage   *model.Usage `json:"usage"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil {
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			for _, choice := range chunk.Choices {
				text.WriteString(choice.Delta.Content)
			}
		}
		return nil
	})
	if usage == nil || usage.TotalTokens == 0 {
		usage = openai.ResponseText2Usage(text.String(), m.ActualModelName, m.PromptTokens)
	}
	usage.NormalizeCacheDetails()
	return usage, err
}

// relayStream keeps the original SSE fields and applies the shared output
// limiter. MiniMax endpoint parsers own error detection and usage aggregation.
func relayStream(c *gin.Context, resp *http.Response, m *meta.Meta, consume func(string, string) *model.ErrorWithStatusCode) *model.ErrorWithStatusCode {
	defer resp.Body.Close()
	copyResponseHeaders(c, resp.Header)
	common.SetEventStreamHeaders(c)
	c.Status(resp.StatusCode)
	lines := make([]string, 0, 4)
	flush := func() *model.ErrorWithStatusCode {
		if len(lines) == 0 {
			return nil
		}
		event, data := common.ParseSSEEvent(lines)
		upstreamErr := consume(event, data)
		if err := openai.WriteThrottledSSEEvent(c, lines, event, m.ActualModelName); err != nil {
			return openai.ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError)
		}
		lines = lines[:0]
		return upstreamErr
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	active := func() bool { return !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) }
	for active() && scanner.Scan() {
		if scanner.Text() == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	if active() {
		return flush()
	}
	return nil
}
