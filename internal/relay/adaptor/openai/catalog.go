package openai

import (
	"github.com/yeying-community/router/internal/relay/adaptor/ai360"
	"github.com/yeying-community/router/internal/relay/adaptor/baichuan"
	"github.com/yeying-community/router/internal/relay/adaptor/baiduv2"
	"github.com/yeying-community/router/internal/relay/adaptor/doubao"
	"github.com/yeying-community/router/internal/relay/adaptor/groq"
	"github.com/yeying-community/router/internal/relay/adaptor/lingyiwanwu"
	"github.com/yeying-community/router/internal/relay/adaptor/mistral"
	"github.com/yeying-community/router/internal/relay/adaptor/moonshot"
	"github.com/yeying-community/router/internal/relay/adaptor/novita"
	"github.com/yeying-community/router/internal/relay/adaptor/openrouter"
	"github.com/yeying-community/router/internal/relay/adaptor/siliconflow"
	"github.com/yeying-community/router/internal/relay/adaptor/stepfun"
	"github.com/yeying-community/router/internal/relay/adaptor/togetherai"
	"github.com/yeying-community/router/internal/relay/adaptor/xai"
	"github.com/yeying-community/router/internal/relay/adaptor/xunfeiv2"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
)

func GetChannelModelCatalog(channelProtocol int) (string, []string) {
	switch channelProtocol {
	case relaychannel.Azure:
		return "azure", ModelList
	case relaychannel.AI360:
		return "360", ai360.ModelList
	case relaychannel.Moonshot:
		return "moonshot", moonshot.ModelList
	case relaychannel.Baichuan:
		return "baichuan", baichuan.ModelList
	case relaychannel.Mistral:
		return "mistralai", mistral.ModelList
	case relaychannel.Groq:
		return "groq", groq.ModelList
	case relaychannel.LingYiWanWu:
		return "lingyiwanwu", lingyiwanwu.ModelList
	case relaychannel.StepFun:
		return "stepfun", stepfun.ModelList
	case relaychannel.DeepSeek:
		return "deepseek", []string{}
	case relaychannel.TogetherAI:
		return "together.ai", togetherai.ModelList
	case relaychannel.VolcEngine:
		return "doubao", doubao.ModelList
	case relaychannel.Novita:
		return "novita", novita.ModelList
	case relaychannel.SiliconFlow:
		return "siliconflow", siliconflow.ModelList
	case relaychannel.XAI:
		return "xai", xai.ModelList
	case relaychannel.BaiduV2:
		return "baiduv2", baiduv2.ModelList
	case relaychannel.XunfeiV2:
		return "xunfeiv2", xunfeiv2.ModelList
	case relaychannel.OpenRouter:
		return "openrouter", openrouter.ModelList
	default:
		return "openai", ModelList
	}
}
