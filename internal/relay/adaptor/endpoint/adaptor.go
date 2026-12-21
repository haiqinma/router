package endpoint

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/adaptor"
	"github.com/yeying-community/router/internal/relay/adaptor/anthropic"
	"github.com/yeying-community/router/internal/relay/adaptor/gemini"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

// Adaptor applies an endpoint binding to a reusable wire-format adaptor.
// The binding decides the upstream path and authentication details. The wire
// format determines which existing request and response implementation is used.
type Adaptor struct {
	Kind     string
	delegate adaptor.Adaptor
}

func New(kind string) *Adaptor {
	return &Adaptor{Kind: adminmodel.NormalizeChannelEndpointAdapter(kind)}
}

func (a *Adaptor) Init(m *meta.Meta) {
	if m == nil {
		return
	}
	a.Kind = adminmodel.NormalizeChannelEndpointAdapter(m.EndpointAdapter)
	a.delegate = a.newDelegate()
	if a.delegate != nil {
		a.delegate.Init(m)
	}
}

func (a *Adaptor) newDelegate() adaptor.Adaptor {
	switch a.Kind {
	case adminmodel.ChannelEndpointAdapterMessages:
		return &anthropic.Adaptor{}
	case adminmodel.ChannelEndpointAdapterChatCompletions,
		adminmodel.ChannelEndpointAdapterResponses,
		adminmodel.ChannelEndpointAdapterEmbeddings:
		return &openai.Adaptor{}
	case adminmodel.ChannelEndpointAdapterGeminiContent:
		return &gemini.Adaptor{}
	default:
		return nil
	}
}

func (a *Adaptor) ensureDelegate() (adaptor.Adaptor, error) {
	if a.delegate == nil {
		a.delegate = a.newDelegate()
	}
	if a.delegate == nil {
		return nil, fmt.Errorf("unsupported endpoint adapter %q", a.Kind)
	}
	return a.delegate, nil
}

func (a *Adaptor) GetRequestURL(m *meta.Meta) (string, error) {
	if m == nil {
		return "", errors.New("meta is nil")
	}
	path := strings.TrimSpace(m.UpstreamRequestPath)
	if path == "" || isDefaultRouterPathForAdapter(a.Kind, path) {
		if a.Kind == adminmodel.ChannelEndpointAdapterGeminiContent {
			d, err := a.ensureDelegate()
			if err != nil {
				return "", err
			}
			delegateMeta := *m
			delegateMeta.UpstreamRequestPath = ""
			return d.GetRequestURL(&delegateMeta)
		}
		path = defaultPath(a.Kind, m.UpstreamMode)
	}
	path = strings.ReplaceAll(path, "{model}", url.PathEscape(strings.TrimSpace(m.ActualModelName)))
	base := strings.TrimRight(strings.TrimSpace(m.BaseURL), "/")
	if base == "" {
		return "", errors.New("endpoint base URL is empty")
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path, nil
	}
	if shouldTrimVersionPath(base, path) {
		return base + strings.TrimPrefix(path, "/v1"), nil
	}
	return base + "/" + strings.TrimLeft(path, "/"), nil
}

func isDefaultRouterPathForAdapter(kind string, path string) bool {
	normalized := strings.ToLower(strings.TrimSpace(path))
	switch kind {
	case adminmodel.ChannelEndpointAdapterChatCompletions:
		return normalized == "/v1/chat/completions"
	case adminmodel.ChannelEndpointAdapterMessages:
		return normalized == "/v1/messages"
	case adminmodel.ChannelEndpointAdapterResponses:
		return normalized == "/v1/responses"
	case adminmodel.ChannelEndpointAdapterEmbeddings:
		return normalized == "/v1/embeddings"
	case adminmodel.ChannelEndpointAdapterGeminiContent:
		return normalized == "/v1/chat/completions"
	default:
		return false
	}
}

func shouldTrimVersionPath(base string, path string) bool {
	base = strings.ToLower(strings.TrimRight(strings.TrimSpace(base), "/"))
	path = strings.ToLower(strings.TrimSpace(path))
	if !strings.HasPrefix(path, "/v1/") {
		return false
	}
	return strings.HasSuffix(base, "/v1") ||
		strings.HasSuffix(base, "/openai") ||
		strings.HasSuffix(base, "/v1beta/openai")
}

func defaultPath(kind string, mode int) string {
	switch kind {
	case adminmodel.ChannelEndpointAdapterMessages:
		return "/v1/messages"
	case adminmodel.ChannelEndpointAdapterResponses:
		return "/v1/responses"
	case adminmodel.ChannelEndpointAdapterEmbeddings:
		return "/v1/embeddings"
	case adminmodel.ChannelEndpointAdapterChatCompletions:
		return "/v1/chat/completions"
	default:
		switch mode {
		case relaymode.Messages:
			return "/v1/messages"
		case relaymode.Responses:
			return "/v1/responses"
		case relaymode.Embeddings:
			return "/v1/embeddings"
		default:
			return "/v1/chat/completions"
		}
	}
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, m *meta.Meta) error {
	if m == nil {
		return errors.New("meta is nil")
	}
	adaptor.SetupCommonRequestHeader(c, req, m)
	if m != nil && m.IsStream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}

	// Credentials always come from the channel secret. headers_json is only for
	// non-sensitive integration headers and cannot replace credential headers.
	authMode := strings.ToLower(strings.TrimSpace(m.EndpointAuthMode))
	if authMode == "" {
		if a.Kind == adminmodel.ChannelEndpointAdapterMessages {
			authMode = adminmodel.ChannelEndpointAuthModeXAPIKey
		} else if a.Kind == adminmodel.ChannelEndpointAdapterGeminiContent {
			authMode = adminmodel.ChannelEndpointAuthModeGoogleKey
		} else {
			authMode = adminmodel.ChannelEndpointAuthModeBearer
		}
	}
	switch authMode {
	case adminmodel.ChannelEndpointAuthModeBearer:
		req.Header.Set("Authorization", "Bearer "+m.APIKey)
	case adminmodel.ChannelEndpointAuthModeXAPIKey:
		req.Header.Set("x-api-key", m.APIKey)
	case adminmodel.ChannelEndpointAuthModeAPIKey:
		req.Header.Set("api-key", m.APIKey)
	case adminmodel.ChannelEndpointAuthModeGoogleKey:
		req.Header.Set("x-goog-api-key", m.APIKey)
	case adminmodel.ChannelEndpointAuthModeNone:
	default:
		return fmt.Errorf("unsupported endpoint auth mode %q", authMode)
	}

	if a.Kind == adminmodel.ChannelEndpointAdapterMessages {
		if req.Header.Get("anthropic-version") == "" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
	}
	if raw := strings.TrimSpace(m.EndpointHeadersJSON); raw != "" {
		var headers map[string]any
		if err := json.Unmarshal([]byte(raw), &headers); err != nil {
			return fmt.Errorf("parse endpoint headers failed: %w", err)
		}
		for key, value := range headers {
			key = strings.TrimSpace(key)
			if key == "" || isCredentialHeader(key) {
				continue
			}
			text := strings.TrimSpace(fmt.Sprint(value))
			if text != "" {
				req.Header.Set(key, text)
			}
		}
	}
	return nil
}

func isCredentialHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "api-key", "x-api-key", "x-goog-api-key":
		return true
	default:
		return false
	}
}

func (a *Adaptor) ConvertRequest(c *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	d, err := a.ensureDelegate()
	if err != nil {
		return nil, err
	}
	return d.ConvertRequest(c, relayMode, request)
}

func (a *Adaptor) ConvertImageRequest(request *model.ImageRequest) (any, error) {
	d, err := a.ensureDelegate()
	if err != nil {
		return nil, err
	}
	return d.ConvertImageRequest(request)
}

func (a *Adaptor) DoRequest(c *gin.Context, m *meta.Meta, requestBody io.Reader) (*http.Response, error) {
	return adaptor.DoRequestHelper(a, c, m, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, m *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	d, err := a.ensureDelegate()
	if err != nil {
		return nil, &model.ErrorWithStatusCode{
			Error: model.Error{
				Message: err.Error(),
				Type:    "endpoint_adapter_error",
			},
			StatusCode: http.StatusInternalServerError,
		}
	}
	return d.DoResponse(c, resp, m)
}

func (a *Adaptor) GetModelList() []string { return nil }

func (a *Adaptor) GetChannelName() string { return "endpoint:" + a.Kind }

// ApplyParameters adds the configured provider-specific request parameters to
// a JSON request. Configured values are authoritative because they describe
// the selected upstream endpoint contract. Empty configuration leaves the
// request byte-for-byte unchanged.
func ApplyParameters(m *meta.Meta, raw []byte) ([]byte, error) {
	if m == nil || len(raw) == 0 || strings.TrimSpace(m.EndpointParametersJSON) == "" {
		return raw, nil
	}
	if first := strings.TrimSpace(string(raw)); first == "" || !strings.HasPrefix(first, "{") {
		return raw, nil
	}
	var parameters map[string]any
	if err := json.Unmarshal([]byte(m.EndpointParametersJSON), &parameters); err != nil {
		return nil, fmt.Errorf("parse endpoint parameters failed: %w", err)
	}
	if len(parameters) == 0 {
		return raw, nil
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse endpoint request failed: %w", err)
	}
	for key, value := range parameters {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "model") {
			continue
		}
		payload[key] = value
	}
	updated, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal endpoint request failed: %w", err)
	}
	return updated, nil
}
