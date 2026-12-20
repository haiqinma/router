package controller

import (
	"encoding/json"
	"strings"
	"testing"

	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/apitype"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestResolveLegacyCompletionsDoesNotFallBackToChat(t *testing.T) {
	request := &meta.Meta{
		Mode: relaymode.Completions, RequestURLPath: "/v1/completions",
		PersonalChannelID: "legacy-endpoint-guard",
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model: "gpt-4.1", Type: adminmodel.ProviderModelTypeText,
			Selected: true, Endpoint: adminmodel.ChannelModelEndpointChat,
		}},
	}
	if mode, endpoint, err := resolveChannelTextUpstream(request, "gpt-4.1", "gpt-4.1"); err == nil || !strings.Contains(err.Error(), "/v1/completions") {
		t.Fatalf("legacy request resolved as mode=%d endpoint=%q err=%v, want explicit legacy endpoint rejection", mode, endpoint, err)
	}
}

func TestConvertTextRequestForUpstreamRejectsLegacyCompletionsConversion(t *testing.T) {
	for _, modes := range [][2]int{
		{relaymode.Completions, relaymode.ChatCompletions},
		{relaymode.ChatCompletions, relaymode.Completions},
		{relaymode.Completions, relaymode.Responses},
		{relaymode.Messages, relaymode.Completions},
	} {
		if _, err := convertTextRequestForUpstream(&relaymodel.GeneralOpenAIRequest{Model: "legacy"}, modes[0], modes[1]); err == nil {
			t.Errorf("text conversion from mode %d to %d was allowed", modes[0], modes[1])
		}
	}
}

func TestResolveChannelTextUpstreamOpenAIResponsesModelDownstreamChatRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.ChatCompletions,
		RequestURLPath: adminmodel.ChannelModelEndpointChat,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:     "gpt-4.1",
			Type:      adminmodel.ProviderModelTypeText,
			Selected:  true,
			Endpoint:  adminmodel.ChannelModelEndpointResponses,
			SortOrder: 1,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-4.1", "gpt-4.1")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint-not-supported error")
	}
}

func TestResolveChannelTextUpstreamOpenAIResponsesWithoutEndpointTruthRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.Responses,
		RequestURLPath: adminmodel.ChannelModelEndpointResponses,
		APIType:        apitype.OpenAI,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:     "gpt-4.1",
			Type:      adminmodel.ProviderModelTypeText,
			Selected:  true,
			Endpoint:  adminmodel.ChannelModelEndpointResponses,
			SortOrder: 1,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-4.1", "gpt-4.1")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint truth required error")
	}
}

func TestResolveChannelTextUpstreamAnthropicMessagesWithoutEndpointTruthRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.Messages,
		RequestURLPath: adminmodel.ChannelModelEndpointMessages,
		APIType:        apitype.Anthropic,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:     "claude-sonnet-4-6",
			Type:      adminmodel.ProviderModelTypeText,
			Selected:  true,
			Endpoint:  adminmodel.ChannelModelEndpointMessages,
			SortOrder: 1,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "claude-sonnet-4-6", "claude-sonnet-4-6")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint truth required error")
	}
}

func TestResolveChannelTextUpstreamAnthropicMessagesModelDownstreamChatRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.ChatCompletions,
		RequestURLPath: adminmodel.ChannelModelEndpointChat,
		APIType:        apitype.Anthropic,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:     "claude-sonnet-4-6",
			Type:      adminmodel.ProviderModelTypeText,
			Selected:  true,
			Endpoint:  adminmodel.ChannelModelEndpointMessages,
			SortOrder: 1,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "claude-sonnet-4-6", "claude-sonnet-4-6")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint-not-supported error")
	}
}

func TestResolveChannelTextUpstreamOpenAIDirectChatWithoutEndpointTruthRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.ChatCompletions,
		RequestURLPath: adminmodel.ChannelModelEndpointChat,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:     "gpt-4.1",
			Type:      adminmodel.ProviderModelTypeText,
			Selected:  true,
			Endpoint:  adminmodel.ChannelModelEndpointChat,
			Endpoints: []string{adminmodel.ChannelModelEndpointChat, adminmodel.ChannelModelEndpointResponses},
			SortOrder: 1,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-4.1", "gpt-4.1")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint truth required error")
	}
}

func TestResolveChannelTextUpstreamPersonalResponsesUsesRuntimeEndpointMetadata(t *testing.T) {
	meta := &meta.Meta{
		ChannelId:      "personal:connection-id",
		Mode:           relaymode.Responses,
		RequestURLPath: adminmodel.ChannelModelEndpointResponses,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:          "gpt-5.6-sol",
			Type:           adminmodel.ProviderModelTypeText,
			Selected:       true,
			Endpoint:       adminmodel.ChannelModelEndpointResponses,
			Endpoints:      []string{adminmodel.ChannelModelEndpointResponses},
			PublishEnabled: true,
			PublishStatus:  adminmodel.ChannelModelPublishStatusPublished,
		}},
	}

	mode, endpoint, err := resolveChannelTextUpstream(meta, "gpt-5.6-sol", "gpt-5.6-sol")
	if err != nil {
		t.Fatalf("resolveChannelTextUpstream() error = %v", err)
	}
	if mode != relaymode.Responses || endpoint != adminmodel.ChannelModelEndpointResponses {
		t.Fatalf("resolveChannelTextUpstream() = mode %d endpoint %q, want Responses %q", mode, endpoint, adminmodel.ChannelModelEndpointResponses)
	}
}

func TestResolveChannelTextUpstreamOpenAIChatOnlyModelDownstreamResponsesRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.Responses,
		RequestURLPath: adminmodel.ChannelModelEndpointResponses,
		APIType:        apitype.OpenAI,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:    "gpt-4.1",
			Type:     adminmodel.ProviderModelTypeText,
			Selected: true,
			Endpoint: adminmodel.ChannelModelEndpointChat,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-4.1", "gpt-4.1")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint-not-supported error")
	}
}

func TestResolveChannelTextUpstreamUsesPersonalConnectionEndpoint(t *testing.T) {
	request := &meta.Meta{
		Mode: relaymode.Responses, RequestURLPath: adminmodel.ChannelModelEndpointResponses,
		PersonalChannelID:   "owner-connection",
		ChannelModelConfigs: adminmodel.BuildDefaultChannelModelsWithProtocol([]string{"gpt-5.6-sol"}, relaychannel.OpenAI),
	}
	request.ChannelModelConfigs[0].PublishEnabled = true
	request.ChannelModelConfigs[0].PublishStatus = adminmodel.ChannelModelPublishStatusPublished

	mode, endpoint, err := resolveChannelTextUpstream(request, "gpt-5.6-sol", "gpt-5.6-sol")
	if mode != relaymode.Responses || endpoint != adminmodel.ChannelModelEndpointResponses || err != nil {
		t.Fatalf("personal Responses route = (%d, %q, %v)", mode, endpoint, err)
	}
	request.RequestURLPath = adminmodel.ChannelModelEndpointMessages
	if _, _, err := resolveChannelTextUpstream(request, "gpt-5.6-sol", "gpt-5.6-sol"); err == nil {
		t.Fatal("personal OpenAI connection accepted an undeclared Messages endpoint")
	}
}

func TestResolveChannelTextUpstreamCommunityOfferEmbeddingsUsesDeclaredEndpoint(t *testing.T) {
	meta := &meta.Meta{
		Mode:             relaymode.Embeddings,
		RequestURLPath:   adminmodel.ChannelModelEndpointEmbeddings,
		CommunityOfferID: "offer-1",
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model: "text-embedding-3-large", Type: adminmodel.ProviderModelTypeEmbedding,
			Selected: true, PublishEnabled: true, PublishStatus: adminmodel.ChannelModelPublishStatusPublished,
			Endpoint: adminmodel.ChannelModelEndpointEmbeddings,
		}},
	}
	mode, endpoint, err := resolveChannelTextUpstream(meta, "text-embedding-3-large", "text-embedding-3-large")
	if err != nil || mode != relaymode.Embeddings || endpoint != adminmodel.ChannelModelEndpointEmbeddings {
		t.Fatalf("resolve community embeddings = mode=%d endpoint=%q err=%v", mode, endpoint, err)
	}
}

func TestResolveChannelTextUpstreamRejectsWhenRequestedModelNotSelected(t *testing.T) {
	meta := &meta.Meta{
		Mode: relaymode.ChatCompletions,
		ChannelModelConfigs: []adminmodel.ChannelModel{{
			Model:    "gpt-4.1",
			Type:     adminmodel.ProviderModelTypeText,
			Selected: true,
			Endpoint: adminmodel.ChannelModelEndpointResponses,
		}},
	}

	_, _, err := resolveChannelTextUpstream(meta, "unknown", "unknown")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want model-not-selected error")
	}
}

func TestResolveChannelTextUpstreamNoModelConfigsOpenAIDownstreamChatRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.ChatCompletions,
		RequestURLPath: adminmodel.ChannelModelEndpointChat,
		APIType:        apitype.OpenAI,
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-5.4", "gpt-5.4")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint config required error")
	}
}

func TestResolveChannelTextUpstreamNoModelConfigsAnthropicDownstreamMessagesRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.Messages,
		RequestURLPath: adminmodel.ChannelModelEndpointMessages,
		APIType:        apitype.Anthropic,
	}

	_, _, err := resolveChannelTextUpstream(meta, "claude-sonnet-4-6", "claude-sonnet-4-6")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want endpoint config required error")
	}
}

func TestResolveChannelTextUpstreamNoModelConfigsAnthropicDownstreamChatRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.ChatCompletions,
		RequestURLPath: adminmodel.ChannelModelEndpointChat,
		APIType:        apitype.Anthropic,
	}

	_, _, err := resolveChannelTextUpstream(meta, "claude-sonnet-4-6", "claude-sonnet-4-6")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want unsupported chat error")
	}
}

func TestResolveChannelTextUpstreamNoModelConfigsOpenAIMessagesRejected(t *testing.T) {
	meta := &meta.Meta{
		Mode:           relaymode.Messages,
		RequestURLPath: adminmodel.ChannelModelEndpointMessages,
		APIType:        apitype.OpenAI,
	}

	_, _, err := resolveChannelTextUpstream(meta, "gpt-5.4", "gpt-5.4")
	if err == nil {
		t.Fatalf("resolveChannelTextUpstream returned nil error, want unsupported messages error")
	}
}

func TestSupportsMessagesUpstreamDeepSeek(t *testing.T) {
	if !supportsMessagesUpstream(&meta.Meta{ChannelProtocol: relaychannel.DeepSeek, APIType: apitype.OpenAI}) {
		t.Fatal("supportsMessagesUpstream returned false for deepseek, want true")
	}
}

func TestSupportsMessagesUpstreamZhipu(t *testing.T) {
	if !supportsMessagesUpstream(&meta.Meta{ChannelProtocol: relaychannel.Zhipu, APIType: apitype.Zhipu}) {
		t.Fatal("supportsMessagesUpstream returned false for zhipu, want true")
	}
}

func TestConvertTextRequestForUpstreamRejectsChatToResponses(t *testing.T) {
	req := &relaymodel.GeneralOpenAIRequest{
		Model: "gpt-4.1",
		Messages: []relaymodel.Message{{
			Role:    "user",
			Content: "hello",
		}},
		MaxTokens: 128,
	}

	if _, err := convertTextRequestForUpstream(req, relaymode.ChatCompletions, relaymode.Responses); err == nil {
		t.Fatalf("convertTextRequestForUpstream returned nil error, want endpoint-conversion error")
	}
}

func TestConvertTextRequestForUpstreamRejectsResponsesToChat(t *testing.T) {
	req := &relaymodel.GeneralOpenAIRequest{
		Model:           "gpt-4.1",
		Input:           "hello",
		MaxOutputTokens: func() *int { value := 256; return &value }(),
	}

	if _, err := convertTextRequestForUpstream(req, relaymode.Responses, relaymode.ChatCompletions); err == nil {
		t.Fatalf("convertTextRequestForUpstream returned nil error, want endpoint-conversion error")
	}
}

func TestConvertTextRequestForUpstreamRejectsResponsesToMessages(t *testing.T) {
	req := &relaymodel.GeneralOpenAIRequest{
		Model:           "claude-sonnet-4-6",
		Input:           "hello from responses input",
		Instructions:    "reply in haiku form",
		MaxOutputTokens: func() *int { value := 320; return &value }(),
	}

	if _, err := convertTextRequestForUpstream(req, relaymode.Responses, relaymode.Messages); err == nil {
		t.Fatalf("convertTextRequestForUpstream returned nil error, want endpoint-conversion error")
	}
}

func TestConvertTextRequestForUpstreamSameModePassesThrough(t *testing.T) {
	req := &relaymodel.GeneralOpenAIRequest{
		Model: "gpt-4.1",
		Messages: []relaymodel.Message{{
			Role:    "user",
			Content: "hello",
		}},
		MaxTokens: 128,
	}

	converted, err := convertTextRequestForUpstream(req, relaymode.ChatCompletions, relaymode.ChatCompletions)
	if err != nil {
		t.Fatalf("convertTextRequestForUpstream returned error: %v", err)
	}
	if len(converted.Messages) != 1 || converted.Messages[0].StringContent() != "hello" {
		t.Fatalf("converted.Messages = %#v, want original chat message", converted.Messages)
	}
}

func TestNormalizeMessagesRequestBodyUpdatesModel(t *testing.T) {
	raw := []byte(`{"model":"claude-old","messages":[{"role":"user","content":"hello"}],"stream":true}`)
	normalized, err := normalizeMessagesRequestBody(raw, "claude-sonnet-4-6")
	if err != nil {
		t.Fatalf("normalizeMessagesRequestBody returned error: %v", err)
	}

	payload := map[string]any{}
	if err := json.Unmarshal(normalized, &payload); err != nil {
		t.Fatalf("json.Unmarshal normalized body returned error: %v", err)
	}
	if payload["model"] != "claude-sonnet-4-6" {
		t.Fatalf("payload.model = %#v, want %q", payload["model"], "claude-sonnet-4-6")
	}
	if payload["stream"] != true {
		t.Fatalf("payload.stream = %#v, want true", payload["stream"])
	}
}
