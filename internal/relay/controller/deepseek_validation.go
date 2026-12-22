package controller

import (
	"strings"

	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/adaptor/deepseek"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
)

func validateProviderSpecificTextRequest(meta *meta.Meta, textRequest *relaymodel.GeneralOpenAIRequest, rawBody []byte) error {
	if meta == nil || textRequest == nil {
		return nil
	}
	provider := ""
	if row, ok := adminmodel.FindSelectedChannelModelConfig(meta.ChannelModelConfigs, meta.OriginModelName, textRequest.Model); ok {
		provider = strings.ToLower(strings.TrimSpace(row.Provider))
	}
	if provider != "deepseek" && (provider != "" || meta.ChannelProtocol != relaychannel.DeepSeek) {
		return nil
	}
	baseURL := meta.BaseURL
	if meta.EndpointAdapter != "deepseek" {
		// Aggregate connections and explicit bindings define their own URL layout.
		baseURL = ""
	}
	return deepseek.ValidateTextRequest(baseURL, textRequest)
}
