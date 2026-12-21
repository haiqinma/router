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

// GetAdaptorForMeta selects an explicit endpoint binding when one exists.
// Empty and legacy bindings intentionally preserve the channel-level behavior
// until the channel endpoint has been migrated to an explicit wire adapter.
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
		case adminmodel.ChannelEndpointAdapterRealtime:
			// WebSocket realtime routing still uses the dedicated channel
			// implementation. Endpoint-level realtime bindings are rejected
			// until a transport-aware adapter is available.
			return nil
		case adminmodel.ChannelEndpointAdapterLegacy:
			// Fall through to the historical channel adapter.
		case "":
			// Empty bindings are historical rows.
		default:
			return nil
		}
	}
	if m == nil {
		return nil
	}
	return GetAdaptor(m.APIType)
}
