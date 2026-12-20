package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/internal/relay/adaptor"
	"github.com/yeying-community/router/internal/relay/adaptor/baiduv2"
	"github.com/yeying-community/router/internal/relay/adaptor/deepseek"
	"github.com/yeying-community/router/internal/relay/adaptor/doubao"
	"github.com/yeying-community/router/internal/relay/adaptor/geminiv2"
	"github.com/yeying-community/router/internal/relay/adaptor/minimax"
	"github.com/yeying-community/router/internal/relay/adaptor/novita"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

type Adaptor struct {
	ChannelProtocol int
}

func (a *Adaptor) Init(meta *meta.Meta) {
	a.ChannelProtocol = meta.ChannelProtocol
}

func (a *Adaptor) GetRequestURL(meta *meta.Meta) (string, error) {
	upstreamMode := meta.Mode
	if meta.UpstreamMode != 0 {
		upstreamMode = meta.UpstreamMode
	}
	if meta.ChannelProtocol == relaychannel.DeepSeek && upstreamMode == relaymode.Messages {
		return deepseek.MessagesURL(meta.BaseURL), nil
	}
	requestURLPath := meta.RequestURLPath
	if strings.TrimSpace(meta.UpstreamRequestPath) != "" {
		requestURLPath = meta.UpstreamRequestPath
	}
	switch meta.ChannelProtocol {
	case relaychannel.Azure:
		if upstreamMode == relaymode.ImagesGenerations {
			fullRequestURL := fmt.Sprintf("%s/openai/deployments/%s/images/generations?api-version=%s", meta.BaseURL, meta.ActualModelName, meta.Config.APIVersion)
			return fullRequestURL, nil
		}

		requestURL := strings.Split(requestURLPath, "?")[0]
		requestURL = fmt.Sprintf("%s?api-version=%s", requestURL, meta.Config.APIVersion)
		task := strings.TrimPrefix(requestURL, "/v1/")
		model_ := meta.ActualModelName
		model_ = strings.Replace(model_, ".", "", -1)
		// {your endpoint}/openai/deployments/{your azure_model}/chat/completions?api-version={api_version}
		requestURL = fmt.Sprintf("/openai/deployments/%s/%s", model_, task)
		return GetFullRequestURL(meta.BaseURL, requestURL, meta.ChannelProtocol), nil
	case relaychannel.Minimax:
		return minimax.GetRequestURL(meta)
	case relaychannel.VolcEngine:
		return doubao.GetRequestURL(meta)
	case relaychannel.Novita:
		return novita.GetRequestURL(meta)
	case relaychannel.BaiduV2:
		return baiduv2.GetRequestURL(meta)
	case relaychannel.GeminiOpenAICompatible:
		return geminiv2.GetRequestURL(meta)
	default:
		return GetFullRequestURL(meta.BaseURL, requestURLPath, meta.ChannelProtocol), nil
	}
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, meta *meta.Meta) error {
	adaptor.SetupCommonRequestHeader(c, req, meta)
	if meta != nil && meta.Mode == relaymode.AudioSpeech {
		if strings.TrimSpace(req.Header.Get("Accept")) == "" {
			req.Header.Set("Accept", "audio/mpeg")
		}
	} else if meta != nil && meta.IsStream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	upstreamMode := meta.Mode
	if meta.UpstreamMode != 0 {
		upstreamMode = meta.UpstreamMode
	}
	if meta.ChannelProtocol == relaychannel.DeepSeek && upstreamMode == relaymode.Messages {
		deepseek.SetupMessagesRequestHeader(req, meta.APIKey)
		return nil
	}
	if meta.ChannelProtocol == relaychannel.Azure {
		req.Header.Set("api-key", meta.APIKey)
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+meta.APIKey)
	if meta.ChannelProtocol == relaychannel.OpenRouter {
		req.Header.Set("HTTP-Referer", "https://github.com/yeying-community/router")
		req.Header.Set("X-Title", "Router")
	}
	return nil
}

func (a *Adaptor) ConvertRequest(c *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	if request.Stream {
		// always return usage in stream mode
		if request.StreamOptions == nil {
			request.StreamOptions = &model.StreamOptions{}
		}
		request.StreamOptions.IncludeUsage = true
	}
	return request, nil
}

func (a *Adaptor) ConvertImageRequest(request *model.ImageRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return request, nil
}

func (a *Adaptor) DoRequest(c *gin.Context, meta *meta.Meta, requestBody io.Reader) (*http.Response, error) {
	return adaptor.DoRequestHelper(a, c, meta, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, meta *meta.Meta) (usage *model.Usage, err *model.ErrorWithStatusCode) {
	if meta != nil && (meta.Mode == relaymode.Proxy || meta.Mode == relaymode.Realtime) {
		return nil, relayRawResponse(c, resp)
	}
	upstreamMode := meta.Mode
	if meta.UpstreamMode != 0 {
		upstreamMode = meta.UpstreamMode
	}
	if meta.Mode == relaymode.Messages && upstreamMode == relaymode.Messages {
		if meta.IsStream {
			return relayMessagesStreamResponse(c, resp, meta.PromptTokens, meta.ActualModelName)
		}
		return relayMessagesResponse(c, resp, meta.PromptTokens, meta.ActualModelName)
	}
	if upstreamMode == relaymode.Responses {
		if resp == nil {
			return nil, ErrorWrapper(errors.New("resp is nil"), "nil_response", http.StatusInternalServerError)
		}
		if meta.IsStream {
			respErr, usage := StreamResponsesHandler(c, resp, meta.ActualModelName, meta.PromptTokens)
			if respErr != nil {
				return nil, respErr
			}
			if usage != nil && usage.TotalTokens != 0 && usage.PromptTokens == 0 {
				usage.PromptTokens = meta.PromptTokens
				usage.CompletionTokens = usage.TotalTokens - meta.PromptTokens
			}
			return usage, nil
		}
		usage, respErr := relayResponsesResponse(c, resp)
		if respErr != nil {
			return nil, respErr
		}
		return usage, nil
	}
	if meta.IsStream {
		var responseText string
		err, responseText, usage = StreamHandler(c, resp, meta.Mode)
		if usage == nil || usage.TotalTokens == 0 {
			usage = ResponseText2Usage(responseText, meta.ActualModelName, meta.PromptTokens)
		}
		if usage.TotalTokens != 0 && usage.PromptTokens == 0 { // some channels don't return prompt tokens & completion tokens
			usage.PromptTokens = meta.PromptTokens
			usage.CompletionTokens = usage.TotalTokens - meta.PromptTokens
		}
	} else {
		switch meta.Mode {
		case relaymode.ImagesGenerations, relaymode.ImagesEdits:
			err, _ = ImageHandler(c, resp)
		default:
			err, usage = Handler(c, resp, meta.PromptTokens, meta.ActualModelName)
		}
	}
	return
}

func relayRawResponse(c *gin.Context, resp *http.Response) *model.ErrorWithStatusCode {
	copyUpstreamResponseHeaders(c, resp.Header, false)
	c.Writer.WriteHeader(resp.StatusCode)
	_, err := io.Copy(c.Writer, resp.Body)
	if err != nil {
		return ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}
	return nil
}

type responsesUsage struct {
	InputTokens        int                 `json:"input_tokens"`
	OutputTokens       int                 `json:"output_tokens"`
	TotalTokens        int                 `json:"total_tokens"`
	InputTokensDetails *promptTokensDetail `json:"input_tokens_details,omitempty"`
}

// UnmarshalJSON accepts the official Responses usage shape first, while also
// handling provider compatibility fields returned by some OpenAI-compatible
// upstreams. Compatibility fields must never override an official value.
func (u *responsesUsage) UnmarshalJSON(data []byte) error {
	type plain responsesUsage
	var value struct {
		plain
		PromptTokensDetails *promptTokensDetail `json:"prompt_tokens_details,omitempty"`
		CachedTokens        int                 `json:"cached_tokens,omitempty"`
		CacheReadTokens     int                 `json:"cache_read_input_tokens,omitempty"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*u = responsesUsage(value.plain)
	detail := u.InputTokensDetails
	if detail == nil {
		detail = value.PromptTokensDetails
	}
	if detail == nil && (value.CachedTokens > 0 || value.CacheReadTokens > 0) {
		detail = &promptTokensDetail{}
	}
	if detail != nil {
		if detail.CachedTokens == 0 {
			detail.CachedTokens = value.CachedTokens
		}
		if detail.CacheReadTokens == 0 {
			detail.CacheReadTokens = value.CacheReadTokens
		}
	}
	u.InputTokensDetails = detail
	return nil
}

type messagesUsage struct {
	InputTokens         int                 `json:"input_tokens"`
	OutputTokens        int                 `json:"output_tokens"`
	TotalTokens         int                 `json:"total_tokens"`
	InputTokensDetails  *promptTokensDetail `json:"input_tokens_details,omitempty"`
	CachedTokens        int                 `json:"cached_tokens,omitempty"`
	CacheReadTokens     int                 `json:"cache_read_input_tokens,omitempty"`
	CacheCreationTokens int                 `json:"cache_creation_input_tokens,omitempty"`
}

type promptTokensDetail struct {
	CachedTokens        int `json:"cached_tokens,omitempty"`
	CacheReadTokens     int `json:"cache_read_input_tokens,omitempty"`
	CacheCreationTokens int `json:"cache_creation_input_tokens,omitempty"`
}

func (d *promptTokensDetail) UnmarshalJSON(data []byte) error {
	var value struct {
		CachedTokens        int `json:"cached_tokens,omitempty"`
		CacheReadTokens     int `json:"cache_read_input_tokens,omitempty"`
		CacheCreationTokens int `json:"cache_creation_input_tokens,omitempty"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*d = promptTokensDetail{
		CachedTokens:        value.CachedTokens,
		CacheReadTokens:     value.CacheReadTokens,
		CacheCreationTokens: value.CacheCreationTokens,
	}
	return nil
}

type messagesEnvelope struct {
	Usage   *messagesUsage `json:"usage"`
	Message struct {
		Usage *messagesUsage `json:"usage"`
	} `json:"message"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesEnvelope struct {
	Usage *responsesUsage `json:"usage"`
}

func relayMessagesResponse(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.Usage, *model.ErrorWithStatusCode) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return nil, ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}
	copyUpstreamResponseHeaders(c, resp.Header, false)
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(responseBody); err != nil {
		return nil, ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}

	usage := &model.Usage{
		PromptTokens: promptTokens,
	}
	var envelope messagesEnvelope
	if err := json.Unmarshal(responseBody, &envelope); err == nil {
		applyMessagesUsage(usage, envelope.Usage)
		applyMessagesUsage(usage, envelope.Message.Usage)
		if usage.CompletionTokens == 0 && usage.TotalTokens == 0 && len(envelope.Content) > 0 {
			var textBuilder strings.Builder
			for _, item := range envelope.Content {
				if item.Type != "text" {
					continue
				}
				if strings.TrimSpace(item.Text) == "" {
					continue
				}
				textBuilder.WriteString(item.Text)
			}
			if textBuilder.Len() > 0 {
				usage.CompletionTokens = CountTokenText(textBuilder.String(), modelName)
			}
		}
	}
	if usage.PromptTokens == 0 {
		usage.PromptTokens = promptTokens
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage, nil
}

func relayMessagesStreamResponse(c *gin.Context, resp *http.Response, promptTokens int, modelName string) (*model.Usage, *model.ErrorWithStatusCode) {
	if resp == nil {
		return nil, ErrorWrapper(errors.New("resp is nil"), "nil_response", http.StatusInternalServerError)
	}
	copyUpstreamResponseHeaders(c, resp.Header, false)
	c.Writer.WriteHeader(resp.StatusCode)

	scanner := newOpenAIStreamScanner(resp.Body)

	usage := &model.Usage{
		PromptTokens: promptTokens,
	}
	var completionText strings.Builder
	currentEvent := ""
	eventLines := make([]string, 0, 4)
	flushEvent := func() error {
		if len(eventLines) == 0 {
			return nil
		}
		lines := append([]string(nil), eventLines...)
		eventLines = eventLines[:0]
		return WriteThrottledSSEEvent(c, lines, currentEvent, modelName)
	}
	for scanner.Scan() {
		rawLine := scanner.Text()
		line := strings.TrimSuffix(rawLine, "\r")
		if line == "" {
			if err := flushEvent(); err != nil {
				_ = resp.Body.Close()
				return nil, ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError)
			}
			currentEvent = ""
			continue
		}
		eventLines = append(eventLines, line)
		if strings.HasPrefix(line, "event:") {
			currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}

		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}

		payload := map[string]any{}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			continue
		}
		if currentUsage, ok := payload["usage"].(map[string]any); ok {
			applyMessagesUsageMap(usage, currentUsage)
		}
		if messagePayload, ok := payload["message"].(map[string]any); ok {
			if messageUsage, ok := messagePayload["usage"].(map[string]any); ok {
				applyMessagesUsageMap(usage, messageUsage)
			}
		}
		if deltaPayload, ok := payload["delta"].(map[string]any); ok {
			if textDelta, ok := deltaPayload["text"].(string); ok && strings.TrimSpace(textDelta) != "" {
				completionText.WriteString(textDelta)
			}
		}
		if contentBlockPayload, ok := payload["content_block"].(map[string]any); ok {
			if strings.TrimSpace(fmt.Sprint(contentBlockPayload["type"])) == "text" {
				if textPart, ok := contentBlockPayload["text"].(string); ok && strings.TrimSpace(textPart) != "" {
					completionText.WriteString(textPart)
				}
			}
		}
	}
	if err := flushEvent(); err != nil {
		_ = resp.Body.Close()
		return nil, ErrorWrapper(err, "write_response_failed", http.StatusInternalServerError)
	}
	if err := scanner.Err(); err != nil {
		return nil, ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return nil, ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}

	if usage.CompletionTokens == 0 && completionText.Len() > 0 {
		usage.CompletionTokens = CountTokenText(completionText.String(), modelName)
	}
	if usage.PromptTokens == 0 {
		usage.PromptTokens = promptTokens
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	return usage, nil
}

func applyMessagesUsage(target *model.Usage, usage *messagesUsage) {
	if target == nil || usage == nil {
		return
	}
	if usage.InputTokens > 0 {
		target.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens > 0 {
		target.CompletionTokens = usage.OutputTokens
	}
	if usage.TotalTokens > 0 {
		target.TotalTokens = usage.TotalTokens
	}
	applyPromptTokensDetail(target, usage.InputTokensDetails)
	applyPromptTokensDetail(target, &promptTokensDetail{
		CachedTokens:        usage.CachedTokens,
		CacheReadTokens:     usage.CacheReadTokens,
		CacheCreationTokens: usage.CacheCreationTokens,
	})
}

func applyMessagesUsageMap(target *model.Usage, payload map[string]any) {
	if target == nil || payload == nil {
		return
	}
	if inputTokens, ok := parseIntFromAny(payload["input_tokens"]); ok && inputTokens > 0 {
		target.PromptTokens = inputTokens
	}
	if outputTokens, ok := parseIntFromAny(payload["output_tokens"]); ok && outputTokens > 0 {
		target.CompletionTokens = outputTokens
	}
	if totalTokens, ok := parseIntFromAny(payload["total_tokens"]); ok && totalTokens > 0 {
		target.TotalTokens = totalTokens
	}
	if detailPayload, ok := payload["input_tokens_details"].(map[string]any); ok {
		applyPromptTokensDetailMap(target, detailPayload)
	}
	if detailPayload, ok := payload["prompt_tokens_details"].(map[string]any); ok {
		applyPromptTokensDetailMap(target, detailPayload)
	}
}

func applyPromptTokensDetail(target *model.Usage, detail *promptTokensDetail) {
	if target == nil || detail == nil {
		return
	}
	if target.PromptTokensDetails == nil {
		target.PromptTokensDetails = &model.PromptTokensDetails{}
	}
	if detail.CachedTokens > 0 {
		target.PromptTokensDetails.CachedTokens = detail.CachedTokens
	}
	if detail.CacheReadTokens > 0 {
		target.PromptTokensDetails.CacheReadTokens = detail.CacheReadTokens
	}
	if detail.CacheCreationTokens > 0 {
		target.PromptTokensDetails.CacheCreationTokens = detail.CacheCreationTokens
	}
}

func applyPromptTokensDetailMap(target *model.Usage, payload map[string]any) {
	if target == nil || payload == nil {
		return
	}
	detail := &promptTokensDetail{}
	if cachedTokens, ok := parseIntFromAny(payload["cached_tokens"]); ok && cachedTokens > 0 {
		detail.CachedTokens = cachedTokens
	}
	if cacheReadTokens, ok := parseIntFromAny(payload["cache_read_input_tokens"]); ok && cacheReadTokens > 0 {
		detail.CacheReadTokens = cacheReadTokens
	}
	if cacheCreationTokens, ok := parseIntFromAny(payload["cache_creation_input_tokens"]); ok && cacheCreationTokens > 0 {
		detail.CacheCreationTokens = cacheCreationTokens
	}
	applyPromptTokensDetail(target, detail)
}

func parseIntFromAny(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

func relayResponsesResponse(c *gin.Context, resp *http.Response) (*model.Usage, *model.ErrorWithStatusCode) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if err := resp.Body.Close(); err != nil {
		return nil, ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}
	var envelope responsesEnvelope
	var bridgeEnvelope responsesBridgeEnvelope
	_ = json.Unmarshal(responseBody, &bridgeEnvelope)
	_ = json.Unmarshal(responseBody, &envelope)
	rememberResponsesRoutes(c, responseBody)
	copyUpstreamResponseHeaders(c, resp.Header, false)
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(responseBody); err != nil {
		return nil, ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}
	if envelope.Usage == nil {
		return nil, nil
	}
	return &model.Usage{
		PromptTokens:         envelope.Usage.InputTokens,
		CompletionTokens:     envelope.Usage.OutputTokens,
		TotalTokens:          envelope.Usage.TotalTokens,
		PromptTokensDetails:  promptTokensDetailToUsage(envelope.Usage.InputTokensDetails),
		ImageGenerationCalls: countResponsesImageGenerationCalls(bridgeEnvelope),
	}, nil
}

func promptTokensDetailToUsage(detail *promptTokensDetail) *model.PromptTokensDetails {
	if detail == nil {
		return nil
	}
	return &model.PromptTokensDetails{
		CachedTokens:        detail.CachedTokens,
		CacheReadTokens:     detail.CacheReadTokens,
		CacheCreationTokens: detail.CacheCreationTokens,
	}
}

func (a *Adaptor) GetModelList() []string {
	_, modelList := GetCompatibleChannelMeta(a.ChannelProtocol)
	return modelList
}

func (a *Adaptor) GetChannelName() string {
	channelName, _ := GetCompatibleChannelMeta(a.ChannelProtocol)
	return channelName
}
