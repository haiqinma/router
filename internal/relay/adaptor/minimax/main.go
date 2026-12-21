package minimax

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/internal/relay/adaptor"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

const BaseURL = "https://api.minimax.io"

type Adaptor struct{}

var _ adaptor.Adaptor = (*Adaptor)(nil)

func (a *Adaptor) Init(*meta.Meta) {}

func upstreamMode(m *meta.Meta) int {
	if m.UpstreamMode != 0 {
		return m.UpstreamMode
	}
	return m.Mode
}

func (a *Adaptor) GetRequestURL(m *meta.Meta) (string, error) {
	if m == nil {
		return "", errors.New("minimax request metadata is nil")
	}
	var path string
	switch upstreamMode(m) {
	case relaymode.ChatCompletions:
		path = "/v1/chat/completions"
	case relaymode.Messages:
		path = "/anthropic/v1/messages"
	case relaymode.Responses:
		path = "/v1/responses"
	default:
		return "", fmt.Errorf("unsupported relay mode %d for minimax", upstreamMode(m))
	}
	baseURL := strings.TrimSpace(m.BaseURL)
	if baseURL == "" {
		baseURL = BaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", errors.New("invalid minimax base URL")
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	for _, suffix := range []string{"/anthropic/v1", "/anthropic", "/v1"} {
		if strings.HasSuffix(basePath, suffix) {
			basePath = strings.TrimSuffix(basePath, suffix)
			break
		}
	}
	parsed.Path = basePath + path
	parsed.RawPath = ""
	return parsed.String(), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, m *meta.Meta) error {
	adaptor.SetupCommonRequestHeader(c, req, m)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if m.IsStream {
		req.Header.Set("Accept", "text/event-stream")
	}
	req.Header.Set("Authorization", "Bearer "+m.APIKey)
	if upstreamMode(m) == relaymode.Messages {
		version := c.GetHeader("anthropic-version")
		if version == "" {
			version = "2023-06-01"
		}
		req.Header.Set("anthropic-version", version)
	}
	return nil
}

func (a *Adaptor) ConvertRequest(_ *gin.Context, mode int, request *model.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	switch mode {
	case relaymode.ChatCompletions:
		if request.Stream {
			request.StreamOptions = &model.StreamOptions{IncludeUsage: true}
		}
	case relaymode.Messages, relaymode.Responses:
	default:
		return nil, fmt.Errorf("unsupported relay mode %d for minimax", mode)
	}
	return request, nil
}

func (a *Adaptor) ConvertImageRequest(*model.ImageRequest) (any, error) {
	return nil, errors.New("minimax image generation is not supported")
}

// prepareRequestBody preserves endpoint-specific fields, including tool results,
// video inputs, reasoning and output_config, which the general request omits.
func prepareRequestBody(raw []byte, m *meta.Meta) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse minimax request: %w", err)
	}
	if payload == nil {
		return nil, errors.New("minimax request must be a JSON object")
	}
	if strings.TrimSpace(m.ActualModelName) != "" {
		payload["model"], _ = json.Marshal(m.ActualModelName)
	}
	if upstreamMode(m) == relaymode.ChatCompletions && m.IsStream {
		options := make(map[string]json.RawMessage)
		if rawOptions := payload["stream_options"]; len(rawOptions) > 0 && string(rawOptions) != "null" {
			if err := json.Unmarshal(rawOptions, &options); err != nil {
				return nil, fmt.Errorf("parse minimax stream_options: %w", err)
			}
		}
		if options == nil {
			options = make(map[string]json.RawMessage)
		}
		options["include_usage"] = json.RawMessage("true")
		payload["stream_options"], _ = json.Marshal(options)
	}
	return json.Marshal(payload)
}

func (a *Adaptor) DoRequest(c *gin.Context, m *meta.Meta, body io.Reader) (*http.Response, error) {
	if _, err := a.GetRequestURL(m); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	raw, err = prepareRequestBody(raw, m)
	if err != nil {
		return nil, err
	}
	return adaptor.DoRequestHelper(a, c, m, bytes.NewReader(raw))
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, m *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	if resp == nil || resp.Body == nil || m == nil {
		return nil, openai.ErrorWrapper(errors.New("invalid minimax response"), "invalid_response", http.StatusBadGateway)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, openai.ErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
		}
		if upstreamErr := parseUpstreamError(raw); upstreamErr != nil {
			return nil, upstreamErr
		}
		return nil, openai.ErrorWrapper(
			fmt.Errorf("MiniMax returned upstream HTTP %d", resp.StatusCode),
			"upstream_http_error",
			resp.StatusCode,
		)
	}
	switch upstreamMode(m) {
	case relaymode.Messages:
		return relayMessagesResponse(c, resp, m)
	case relaymode.Responses:
		if m.IsStream {
			err, usage := openai.StreamResponsesHandler(c, resp, m.ActualModelName, m.PromptTokens)
			return usage, err
		}
		return openai.RelayResponsesResponse(c, resp)
	case relaymode.ChatCompletions:
		return relayChatResponse(c, resp, m)
	default:
		return nil, openai.ErrorWrapper(errors.New("unsupported minimax response mode"), "unsupported_response_mode", http.StatusBadGateway)
	}
}

func (a *Adaptor) GetModelList() []string { return ModelList }

func (a *Adaptor) GetChannelName() string { return "minimax" }
