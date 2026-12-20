package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/yeying-community/router/common/render"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/conv"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

const (
	done                      = "[DONE]"
	openaiScannerMaxTokenSize = 8 * 1024 * 1024
)

func newOpenAIStreamScanner(body io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(body)
	scanner.Split(bufio.ScanLines)
	scanner.Buffer(make([]byte, 0, 64*1024), openaiScannerMaxTokenSize)
	return scanner
}

func StreamHandler(c *gin.Context, resp *http.Response, relayMode int) (*model.ErrorWithStatusCode, string, *model.Usage) {
	defer resp.Body.Close()
	var responseText strings.Builder
	var usage *model.Usage
	common.SetEventStreamHeaders(c)
	doneRendered := false
	eventLines := make([]string, 0, 4)
	flushEvent := func() error {
		if len(eventLines) == 0 {
			return nil
		}
		lines := append([]string(nil), eventLines...)
		eventLines = eventLines[:0]
		event, data := common.ParseSSEEvent(lines)
		data = strings.TrimSpace(data)
		if data == done {
			doneRendered = true
			return writeResponsesSSEEvent(c, lines, event, "")
		}
		switch relayMode {
		case relaymode.ChatCompletions:
			var streamResponse ChatCompletionsStreamResponse
			if err := json.Unmarshal([]byte(data), &streamResponse); err != nil {
				if data == "" {
					return writeResponsesSSEEvent(c, lines, event, "")
				}
				logger.SysError("error unmarshalling stream response: " + err.Error())
				return writeResponsesSSEEvent(c, lines, event, "")
			}
			if len(streamResponse.Choices) == 0 && streamResponse.Usage == nil {
				// Azure can send an empty data event before any choices.
				return nil
			}
			for _, choice := range streamResponse.Choices {
				responseText.WriteString(conv.AsString(choice.Delta.Content))
			}
			if streamResponse.Usage != nil {
				usage = streamResponse.Usage
			}
		case relaymode.Completions:
			var streamResponse CompletionsStreamResponse
			if err := json.Unmarshal([]byte(data), &streamResponse); err != nil {
				logger.SysError("error unmarshalling stream response: " + err.Error())
				return writeResponsesSSEEvent(c, lines, event, "")
			}
			for _, choice := range streamResponse.Choices {
				responseText.WriteString(choice.Text)
			}
		}
		return writeResponsesSSEEvent(c, lines, event, "")
	}

	scanner := newOpenAIStreamScanner(resp.Body)
	for !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) && scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flushEvent(); err != nil {
				return ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError), responseText.String(), usage
			}
			if doneRendered {
				break
			}
			continue
		}
		eventLines = append(eventLines, line)
	}
	if !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) {
		if err := flushEvent(); err != nil {
			return ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError), responseText.String(), usage
		}
	}

	if err := scanner.Err(); err != nil {
		logOpenAIStreamReadError("chat", err)
	}

	if !doneRendered && !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) {
		render.Done(c)
	}

	err := resp.Body.Close()
	if err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), "", nil
	}

	usage.NormalizeCacheDetails()
	return nil, responseText.String(), usage
}

type responsesStreamEnvelope struct {
	Type     string          `json:"type"`
	Usage    *responsesUsage `json:"usage"`
	Response struct {
		Usage *responsesUsage `json:"usage"`
	} `json:"response"`
}

type responsesStreamTextPayload struct {
	Delta      string `json:"delta"`
	Text       string `json:"text"`
	OutputText string `json:"output_text"`
}

func StreamResponsesHandler(c *gin.Context, resp *http.Response, modelName string, promptTokens int) (*model.ErrorWithStatusCode, *model.Usage) {
	defer resp.Body.Close()
	var responseText strings.Builder
	var usage *model.Usage
	doneRendered := false
	eventLines := make([]string, 0, 4)
	flushEvent := func() error {
		if len(eventLines) == 0 {
			return nil
		}
		lines := append([]string(nil), eventLines...)
		eventLines = eventLines[:0]
		event, data := common.ParseSSEEvent(lines)
		data = strings.TrimSpace(data)
		if data == done {
			doneRendered = true
			return writeResponsesSSEEvent(c, lines, event, modelName)
		}
		if data == "" {
			return writeResponsesSSEEvent(c, lines, event, modelName)
		}
		rememberResponsesRoutes(c, []byte(data))
		var envelope responsesStreamEnvelope
		if err := json.Unmarshal([]byte(data), &envelope); err == nil {
			if event == "" || event == "message" {
				event = envelope.Type
			}
			currentUsage := envelope.Usage
			if currentUsage == nil {
				currentUsage = envelope.Response.Usage
			}
			if currentUsage != nil {
				usage = &model.Usage{
					PromptTokens:        currentUsage.InputTokens,
					CompletionTokens:    currentUsage.OutputTokens,
					TotalTokens:         currentUsage.TotalTokens,
					PromptTokensDetails: promptTokensDetailToUsage(currentUsage.InputTokensDetails),
				}
			}
		}
		var textPayload responsesStreamTextPayload
		if err := json.Unmarshal([]byte(data), &textPayload); err == nil {
			switch {
			case event == "response.output_text.delta" && textPayload.Delta != "":
				responseText.WriteString(textPayload.Delta)
			case textPayload.Text != "":
				responseText.WriteString(textPayload.Text)
			case textPayload.OutputText != "":
				responseText.WriteString(textPayload.OutputText)
			case event != "response.output_text":
				responseText.WriteString(textPayload.Delta)
			}
		}
		return writeResponsesSSEEvent(c, lines, event, modelName)
	}

	common.SetEventStreamHeaders(c)
	scanner := newOpenAIStreamScanner(resp.Body)
	for !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) && scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flushEvent(); err != nil {
				return ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError), nil
			}
			if doneRendered {
				break
			}
			continue
		}
		eventLines = append(eventLines, line)
	}
	if !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) {
		if err := flushEvent(); err != nil {
			return ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError), nil
		}
	}
	if err := scanner.Err(); err != nil {
		logOpenAIStreamReadError("responses", err)
	}
	if !doneRendered && !c.IsAborted() && (c.Request == nil || c.Request.Context().Err() == nil) {
		render.Done(c)
	}
	if err := resp.Body.Close(); err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}
	if usage == nil || usage.TotalTokens == 0 {
		usage = ResponseText2Usage(responseText.String(), modelName, promptTokens)
	}
	return nil, usage
}

func logOpenAIStreamReadError(kind string, err error) {
	if err == nil {
		return
	}
	lowerMessage := strings.ToLower(strings.TrimSpace(err.Error()))
	switch {
	case errors.Is(err, context.Canceled) || strings.Contains(lowerMessage, "context canceled"):
		logger.SysWarnf("[openai.stream] read_stopped kind=%s reason=context_canceled err=%q", strings.TrimSpace(kind), err.Error())
	case strings.Contains(lowerMessage, "token too long"):
		logger.SysErrorf("[openai.stream] read_failed kind=%s reason=scanner_token_too_long max_token_bytes=%d err=%q", strings.TrimSpace(kind), openaiScannerMaxTokenSize, err.Error())
	default:
		logger.SysErrorf("[openai.stream] read_failed kind=%s err=%q", strings.TrimSpace(kind), err.Error())
	}
}

func previewOpenAINonStreamBody(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	normalized := strings.Join(strings.Fields(trimmed), " ")
	if len(normalized) > 480 {
		return normalized[:480] + "..."
	}
	return normalized
}

func Handler(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.ErrorWithStatusCode, *model.Usage) {
	var textResponse SlimTextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}
	err = json.Unmarshal(responseBody, &textResponse)
	if err != nil {
		logger.Errorf(
			c.Request.Context(),
			"[openai.nonstream] unmarshal_failed status=%d content_type=%q body_preview=%q err=%q",
			resp.StatusCode,
			strings.TrimSpace(resp.Header.Get("Content-Type")),
			previewOpenAINonStreamBody(responseBody),
			err.Error(),
		)
		return ErrorWrapper(err, "unmarshal_response_body_failed", http.StatusInternalServerError), nil
	}
	if textResponse.Error.Type != "" {
		return &model.ErrorWithStatusCode{
			Error:      textResponse.Error,
			StatusCode: resp.StatusCode,
		}, nil
	}
	// Reset response body
	resp.Body = io.NopCloser(bytes.NewBuffer(responseBody))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the HTTPClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	for k, v := range resp.Header {
		c.Writer.Header().Set(k, v[0])
	}
	c.Writer.WriteHeader(resp.StatusCode)
	_, err = io.Copy(c.Writer, resp.Body)
	if err != nil {
		return ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError), nil
	}
	err = resp.Body.Close()
	if err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError), nil
	}

	if textResponse.Usage.TotalTokens == 0 || (textResponse.Usage.PromptTokens == 0 && textResponse.Usage.CompletionTokens == 0) {
		completionTokens := 0
		for _, choice := range textResponse.Choices {
			completionTokens += CountTokenText(choice.Message.StringContent(), modelName)
		}
		textResponse.Usage = model.Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		}
	}
	textResponse.Usage.NormalizeCacheDetails()
	return nil, &textResponse.Usage
}
