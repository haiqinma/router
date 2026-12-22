package relay

import (
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/adaptor"
	"github.com/yeying-community/router/internal/relay/adaptor/aiproxy"
	"github.com/yeying-community/router/internal/relay/adaptor/ali"
	"github.com/yeying-community/router/internal/relay/adaptor/anthropic"
	"github.com/yeying-community/router/internal/relay/adaptor/aws"
	"github.com/yeying-community/router/internal/relay/adaptor/baidu"
	"github.com/yeying-community/router/internal/relay/adaptor/cloudflare"
	"github.com/yeying-community/router/internal/relay/adaptor/cohere"
	"github.com/yeying-community/router/internal/relay/adaptor/coze"
	"github.com/yeying-community/router/internal/relay/adaptor/deepl"
	endpointadaptor "github.com/yeying-community/router/internal/relay/adaptor/endpoint"
	"github.com/yeying-community/router/internal/relay/adaptor/gemini"
	"github.com/yeying-community/router/internal/relay/adaptor/minimax"
	"github.com/yeying-community/router/internal/relay/adaptor/ollama"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/adaptor/palm"
	"github.com/yeying-community/router/internal/relay/adaptor/proxy"
	"github.com/yeying-community/router/internal/relay/adaptor/replicate"
	"github.com/yeying-community/router/internal/relay/adaptor/tencent"
	"github.com/yeying-community/router/internal/relay/adaptor/vertexai"
	volcenginerealtime "github.com/yeying-community/router/internal/relay/adaptor/volcengine/realtime"
	"github.com/yeying-community/router/internal/relay/adaptor/xunfei"
	"github.com/yeying-community/router/internal/relay/adaptor/zhipu"
	"github.com/yeying-community/router/internal/relay/apitype"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
)

func GetAdaptor(apiType int) adaptor.Adaptor {
	switch apiType {
	case apitype.AIProxyLibrary:
		return &aiproxy.Adaptor{}
	case apitype.Ali:
		return &ali.Adaptor{}
	case apitype.Anthropic:
		return &anthropic.Adaptor{}
	case apitype.AwsClaude:
		return &aws.Adaptor{}
	case apitype.Baidu:
		return &baidu.Adaptor{}
	case apitype.Gemini:
		return &gemini.Adaptor{}
	case apitype.MiniMax:
		return &minimax.Adaptor{}
	case apitype.OpenAI:
		return &openai.Adaptor{}
	case apitype.PaLM:
		return &palm.Adaptor{}
	case apitype.Tencent:
		return &tencent.Adaptor{}
	case apitype.Xunfei:
		return &xunfei.Adaptor{}
	case apitype.Zhipu:
		return &zhipu.Adaptor{}
	case apitype.Ollama:
		return &ollama.Adaptor{}
	case apitype.Coze:
		return &coze.Adaptor{}
	case apitype.Cohere:
		return &cohere.Adaptor{}
	case apitype.Cloudflare:
		return &cloudflare.Adaptor{}
	case apitype.DeepL:
		return &deepl.Adaptor{}
	case apitype.VertexAI:
		return &vertexai.Adaptor{}
	case apitype.Proxy:
		return &proxy.Adaptor{}
	case apitype.Replicate:
		return &replicate.Adaptor{}
	case apitype.VolcengineRealtime:
		return &volcenginerealtime.Adaptor{}
	}
	return nil
}

// GetAdaptorForMeta requires a named endpoint adapter. Channel defaults are
// materialized when endpoint configuration is created, never during dispatch.
func GetAdaptorForMeta(m *meta.Meta) adaptor.Adaptor {
	if m != nil {
		binding := adminmodel.NormalizeChannelEndpointAdapter(m.EndpointAdapter)
		switch binding {
		case adminmodel.ChannelEndpointAdapterChatCompletions,
			adminmodel.ChannelEndpointAdapterMessages,
			adminmodel.ChannelEndpointAdapterResponses,
			adminmodel.ChannelEndpointAdapterEmbeddings,
			adminmodel.ChannelEndpointAdapterGeminiContent:
			return endpointadaptor.New(binding)
		default:
			if protocol, ok := relaychannel.NativeEndpointAdapterProtocol(binding); ok {
				if err := adminmodel.ValidateChannelModelEndpointBinding(adminmodel.ChannelModelEndpoint{
					Adapter: binding, UpstreamPath: m.EndpointUpstreamPath, AuthMode: m.EndpointAuthMode,
					HeadersJSON: m.EndpointHeadersJSON, ParametersJSON: m.EndpointParametersJSON,
				}); err != nil {
					return nil
				}
				apiType := relaychannel.ToAPITypeForRequest(protocol, m.RequestURLPath)
				if a := GetAdaptor(apiType); a != nil {
					return &boundProviderAdaptor{Adaptor: a, protocol: protocol, apiType: apiType}
				}
			}
			return nil
		}
	}
	return nil
}
