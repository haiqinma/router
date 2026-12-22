package meta

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/apitype"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/relaymode"
	"github.com/yeying-community/router/internal/relay/routeobs"
)

type Meta struct {
	Mode                   int
	ChannelProtocol        int
	ChannelId              string
	TokenId                string
	TokenName              string
	UserId                 string
	Group                  string
	EntitlementSourceType  string
	EntitlementSourceID    string
	EntitlementSourceName  string
	PersonalChannelID      string
	PersonalChannelName    string
	CommunityOfferID       string
	ModelMapping           map[string]string
	ChannelModelConfigs    []model.ChannelModel
	EndpointPolicies       []model.ChannelModelEndpointPolicy
	EndpointPolicy         *model.ChannelModelEndpointPolicy
	EndpointAdapter        string
	EndpointUpstreamPath   string
	channelBaseURL         string
	EndpointAuthMode       string
	EndpointHeadersJSON    string
	EndpointParametersJSON string
	// BaseURL is the proxy url set in the channel config
	BaseURL  string
	APIKey   string
	APIType  int
	Config   model.ChannelConfig
	IsStream bool
	// OriginModelName is the model name from the raw user request
	OriginModelName string
	// ActualModelName is the model name after mapping
	ActualModelName     string
	RequestURLPath      string
	UpstreamMode        int
	UpstreamRequestPath string
	PromptTokens        int // only for DoResponse
	StartTime           time.Time
	FallbackCount       int
	RouteDecision       string
	FallbackAttempts    string
	RelayErrorType      string
	RelayErrorCode      string
	RelayErrorMessage   string
}

func GetByContext(c *gin.Context) *Meta {
	normalizedPath := relaymode.NormalizePath(c.Request.URL.String())
	meta := Meta{
		Mode:                  relaymode.GetByPath(c.Request.URL.Path),
		ChannelProtocol:       c.GetInt(ctxkey.Channel),
		ChannelId:             c.GetString(ctxkey.ChannelId),
		TokenId:               c.GetString(ctxkey.TokenId),
		TokenName:             c.GetString(ctxkey.TokenName),
		UserId:                c.GetString(ctxkey.Id),
		Group:                 c.GetString(ctxkey.Group),
		EntitlementSourceType: c.GetString(ctxkey.EntitlementSourceType),
		EntitlementSourceID:   c.GetString(ctxkey.EntitlementSourceId),
		EntitlementSourceName: c.GetString(ctxkey.EntitlementSourceName),
		PersonalChannelID:     c.GetString(ctxkey.PersonalChannelID),
		PersonalChannelName:   c.GetString(ctxkey.PersonalChannelName),
		CommunityOfferID:      c.GetString(ctxkey.CommunityOfferID),
		ModelMapping:          c.GetStringMapString(ctxkey.ModelMapping),
		OriginModelName:       c.GetString(ctxkey.RequestModel),
		BaseURL:               c.GetString(ctxkey.BaseURL),
		APIKey:                strings.TrimPrefix(c.Request.Header.Get("Authorization"), "Bearer "),
		RequestURLPath:        normalizedPath,
		UpstreamMode:          relaymode.GetByPath(c.Request.URL.Path),
		UpstreamRequestPath:   normalizedPath,
		StartTime:             time.Now(),
		FallbackCount:         c.GetInt(ctxkey.RelayRetryCount),
		RouteDecision:         routeobs.FinalizedRouteDecisionJSON(c),
		FallbackAttempts:      c.GetString(ctxkey.RelayFallbackAttempts),
		RelayErrorType:        c.GetString(ctxkey.RelayErrorType),
		RelayErrorCode:        c.GetString(ctxkey.RelayErrorCode),
		RelayErrorMessage:     c.GetString(ctxkey.RelayError),
	}
	cfg, ok := c.Get(ctxkey.Config)
	if ok {
		meta.Config = cfg.(model.ChannelConfig)
	}
	if channelModelConfigs, ok := c.Get(ctxkey.ChannelModelConfigs); ok {
		if rows, castOK := channelModelConfigs.([]model.ChannelModel); castOK {
			meta.ChannelModelConfigs = rows
		}
	}
	mappedModel := meta.ModelMapping[meta.OriginModelName]
	meta.ResolveEndpointBinding(meta.RequestURLPath, meta.OriginModelName, mappedModel)
	c.Set(ctxkey.BaseURL, meta.BaseURL)
	return &meta
}

// ResolveEndpointBinding is shared by live relay and administrative model tests.
// Each resolution starts from the channel connection, preventing an earlier
// model or endpoint override from leaking into a subsequent resolution.
func (m *Meta) ResolveEndpointBinding(path string, modelCandidates ...string) {
	if m == nil {
		return
	}
	if m.channelBaseURL == "" {
		m.channelBaseURL = m.Config.GetAPIBaseURL()
		if m.channelBaseURL == "" {
			m.channelBaseURL = m.BaseURL
		}
		if m.channelBaseURL == "" {
			m.channelBaseURL = relaychannel.BaseURLByProtocol(relaychannel.ProtocolByType(m.ChannelProtocol))
		}
	}
	m.BaseURL = m.channelBaseURL
	m.UpstreamRequestPath = path
	m.EndpointUpstreamPath = ""
	m.EndpointAdapter = ""
	m.EndpointAuthMode = ""
	m.EndpointHeadersJSON = ""
	m.EndpointParametersJSON = ""
	// The selected logical model owns its binding. An alias that equals another
	// row's upstream model must not pick that other row's access configuration.
	if row, ok := model.FindSelectedChannelModelConfig(m.ChannelModelConfigs, modelCandidates...); ok {
		modelCandidates = append([]string{row.Model}, modelCandidates...)
	}
	if binding, ok := model.CacheGetChannelModelEndpointBinding(m.ChannelId, path, modelCandidates...); ok {
		m.EndpointAdapter = model.NormalizeChannelEndpointAdapter(binding.Adapter)
		m.EndpointUpstreamPath = strings.TrimSpace(binding.UpstreamPath)
		m.EndpointAuthMode = strings.TrimSpace(binding.AuthMode)
		m.EndpointHeadersJSON = strings.TrimSpace(binding.HeadersJSON)
		m.EndpointParametersJSON = strings.TrimSpace(binding.ParametersJSON)
		if m.EndpointUpstreamPath != "" {
			m.UpstreamRequestPath = m.EndpointUpstreamPath
		}
		if baseURL := strings.TrimSpace(binding.BaseURL); baseURL != "" {
			m.BaseURL = baseURL
		}
	}
	// Personal connections and published services carry an explicit connection
	// declaration instead of platform endpoint rows. Non-model management paths
	// likewise select the declared transport directly.
	if m.PersonalChannelID != "" || m.CommunityOfferID != "" || model.NormalizeRequestedChannelModelEndpoint(path) == "" {
		m.EndpointAdapter = relaychannel.InitialEndpointAdapter(m.ChannelProtocol)
	}
	m.EndpointPolicies = model.CacheGetChannelModelEndpointPolicies(m.ChannelId, path, modelCandidates...)
	m.EndpointPolicy = nil
	if len(m.EndpointPolicies) > 0 {
		m.EndpointPolicy = &m.EndpointPolicies[0]
	}
	if baseURL := model.ResolveChannelModelEndpointAccessPolicyBaseURL(m.EndpointPolicies); baseURL != "" {
		m.BaseURL = baseURL
	}
	m.APIType = relaychannel.ToAPITypeForRequest(m.ChannelProtocol, path, m.RequestURLPath)
	if protocol, ok := relaychannel.NativeEndpointAdapterProtocol(m.EndpointAdapter); ok {
		m.APIType = relaychannel.ToAPITypeForRequest(protocol, path, m.RequestURLPath)
	} else {
		switch m.EndpointAdapter {
		case model.ChannelEndpointAdapterChatCompletions, model.ChannelEndpointAdapterResponses, model.ChannelEndpointAdapterEmbeddings:
			m.APIType = apitype.OpenAI
		case model.ChannelEndpointAdapterMessages:
			m.APIType = apitype.Anthropic
		case model.ChannelEndpointAdapterGeminiContent:
			m.APIType = apitype.Gemini
		default:
			m.APIType = -1
		}
	}
}
