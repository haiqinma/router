package controller

import (
	"github.com/yeying-community/router/internal/relay/adaptor/deepseek"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
)

func validateProviderSpecificTextRequest(meta *meta.Meta, textRequest *relaymodel.GeneralOpenAIRequest, rawBody []byte) error {
	if meta == nil || textRequest == nil {
		return nil
	}
	switch meta.ChannelProtocol {
	case relaychannel.DeepSeek:
		return deepseek.ValidateTextRequest(meta.BaseURL, textRequest)
	default:
		return nil
	}
}
