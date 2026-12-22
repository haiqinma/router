package model

import (
	"testing"

	"github.com/yeying-community/router/common/config"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestNormalizeProviderModelSupportedEndpointsFiltersByModelType(t *testing.T) {
	got := NormalizeProviderModelSupportedEndpoints(ProviderModelTypeText, []string{
		ChannelModelEndpointResponses,
		ChannelModelEndpointImages,
		ChannelModelEndpointChat,
		ChannelModelEndpointResponses,
	})
	if len(got) != 2 || got[0] != ChannelModelEndpointChat || got[1] != ChannelModelEndpointResponses {
		t.Fatalf("NormalizeProviderModelSupportedEndpoints = %#v, want chat+responses", got)
	}
}

func TestValidateChannelModelEndpointBinding(t *testing.T) {
	valid := ChannelModelEndpoint{
		Endpoint:       ChannelModelEndpointChat,
		Adapter:        ChannelEndpointAdapterChatCompletions,
		UpstreamPath:   "/v1/chat/completions",
		AuthMode:       "bearer",
		HeadersJSON:    `{"HTTP-Referer":"https://router.example"}`,
		ParametersJSON: `{"include_usage":true}`,
	}
	if err := ValidateChannelModelEndpointBinding(valid); err != nil {
		t.Fatalf("valid endpoint binding rejected: %v", err)
	}
	for _, testCase := range []ChannelModelEndpoint{
		{Endpoint: ChannelModelEndpointChat},
		{Adapter: "unknown_adapter"},
		{Adapter: "openai", UpstreamPath: "//other.example/chat"},
		{Adapter: "awsclaude", AuthMode: "bearer"},
		{Adapter: "xunfei", UpstreamPath: "/v1/chat/completions"},
		{Adapter: "xunfei", HeadersJSON: `{"X-Region":"east"}`},
		{UpstreamPath: "v1/chat/completions"},
		{HeadersJSON: `{"broken"}`},
		{ParametersJSON: `{`},
		{Endpoint: ChannelModelEndpointChat, Adapter: ChannelEndpointAdapterMessages},
		{Endpoint: ChannelModelEndpointChat, Adapter: ChannelEndpointAdapterChatCompletions, AuthMode: "custom"},
		{Endpoint: ChannelModelEndpointChat, Adapter: ChannelEndpointAdapterChatCompletions, HeadersJSON: `{"Authorization":"secret"}`},
		{Endpoint: ChannelModelEndpointRealtime, Adapter: "realtime"},
	} {
		if err := ValidateChannelModelEndpointBinding(testCase); err == nil {
			t.Fatalf("invalid binding accepted: %#v", testCase)
		}
	}
}

func TestBuildChannelModelEndpointRowsPreservesBinding(t *testing.T) {
	existing := []ChannelModelEndpoint{{
		ChannelId:      "channel-1",
		Model:          "shared-model",
		Endpoint:       ChannelModelEndpointChat,
		Adapter:        ChannelEndpointAdapterChatCompletions,
		UpstreamPath:   "/custom/chat",
		AuthMode:       "bearer",
		HeadersJSON:    `{"X-Provider":"aggregate"}`,
		ParametersJSON: `{"provider":"shared"}`,
		Enabled:        true,
	}}
	rows := []ChannelModel{{
		ChannelId: "channel-1",
		Model:     "shared-model",
		Type:      ProviderModelTypeText,
		Endpoint:  ChannelModelEndpointChat,
		Selected:  true,
	}}
	got := BuildChannelModelEndpointRowsWithProviderEndpoints(existing, rows, nil, relaychannel.OpenAI)
	if len(got) != 1 {
		t.Fatalf("endpoint rows = %d, want 1", len(got))
	}
	if got[0].Adapter != existing[0].Adapter || got[0].UpstreamPath != existing[0].UpstreamPath || got[0].HeadersJSON != existing[0].HeadersJSON || got[0].ParametersJSON != existing[0].ParametersJSON {
		t.Fatalf("endpoint binding was not preserved: %#v", got[0])
	}
}

func TestBuildChannelModelEndpointBindingCacheIndexesByChannelModelEndpoint(t *testing.T) {
	rows := []ChannelModelEndpoint{{
		ChannelId: "channel-1",
		Model:     "claude-on-aggregate",
		Endpoint:  "/v1/messages",
		Adapter:   ChannelEndpointAdapterMessages,
		Enabled:   true,
	}}
	cache := buildChannelModelEndpointBindingCache(rows)
	got, ok := cache["channel-1"]["claude-on-aggregate"][ChannelModelEndpointMessages]
	if !ok || got.Adapter != ChannelEndpointAdapterMessages {
		t.Fatalf("binding cache = %#v, want messages binding", cache)
	}
}

func TestDefaultProviderModelSupportedEndpointsByProvider(t *testing.T) {
	openai := DefaultProviderModelSupportedEndpoints("openai", ProviderModelTypeText, "gpt-5.4")
	if len(openai) != 2 || openai[0] != ChannelModelEndpointResponses || openai[1] != ChannelModelEndpointChat {
		t.Fatalf("openai default endpoints = %#v, want responses+chat", openai)
	}

	openAIRealtime := DefaultProviderModelSupportedEndpoints("openai", ProviderModelTypeAudio, "gpt-realtime-2")
	if len(openAIRealtime) != 1 || openAIRealtime[0] != ChannelModelEndpointRealtime {
		t.Fatalf("openai realtime default endpoints = %#v, want realtime", openAIRealtime)
	}

	regularAudio := DefaultProviderModelSupportedEndpoints("openai", ProviderModelTypeAudio, "tts-1")
	if len(regularAudio) != 1 || regularAudio[0] != ChannelModelEndpointAudio {
		t.Fatalf("openai regular audio default endpoints = %#v, want audio/speech", regularAudio)
	}

	anthropic := DefaultProviderModelSupportedEndpoints("anthropic", ProviderModelTypeText, "claude-opus-4-6")
	if len(anthropic) != 1 || anthropic[0] != ChannelModelEndpointMessages {
		t.Fatalf("anthropic default endpoints = %#v, want messages", anthropic)
	}

	deepSeek := NormalizeProviderModelSupportedEndpointsForModel(
		ProviderModelTypeText,
		"deepseek-v4-pro",
		[]string{ChannelModelEndpointChat, ChannelModelEndpointMessages},
	)
	if len(deepSeek) != 2 || deepSeek[0] != ChannelModelEndpointChat || deepSeek[1] != ChannelModelEndpointMessages {
		t.Fatalf("deepseek normalized endpoints = %#v, want chat+messages", deepSeek)
	}

	embedding := DefaultProviderModelSupportedEndpoints("volcengine", ProviderModelTypeEmbedding, "Seed1.6-Embedding")
	if len(embedding) != 1 || embedding[0] != ChannelModelEndpointEmbeddings {
		t.Fatalf("embedding default endpoints = %#v, want embeddings", embedding)
	}

	volcengineText := DefaultProviderModelSupportedEndpoints("volcengine", ProviderModelTypeText, "doubao-seed-2-0-pro-260215")
	if len(volcengineText) != 2 ||
		volcengineText[0] != ChannelModelEndpointChat ||
		volcengineText[1] != ChannelModelEndpointResponses {
		t.Fatalf("volcengine text default endpoints = %#v, want chat+responses", volcengineText)
	}
	if providerModelEndpointsContain(volcengineText, ChannelModelEndpointMessages) {
		t.Fatalf("volcengine text default endpoints = %#v, should not include messages", volcengineText)
	}

	qwenVL := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeImage, "qwen-vl-max")
	if len(qwenVL) != 1 || qwenVL[0] != ChannelModelEndpointChat {
		t.Fatalf("qwen vl default endpoints = %#v, want chat", qwenVL)
	}

	qwenOmni := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeAudio, "qwen3-omni-flash")
	if len(qwenOmni) != 1 || qwenOmni[0] != ChannelModelEndpointChat {
		t.Fatalf("qwen omni default endpoints = %#v, want chat", qwenOmni)
	}

	qwenRealtime := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeAudio, "qwen3-omni-flash-realtime")
	if len(qwenRealtime) != 1 || qwenRealtime[0] != ChannelModelEndpointRealtime {
		t.Fatalf("qwen realtime default endpoints = %#v, want realtime", qwenRealtime)
	}

	qwenRealtimeTTS := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeAudio, "qwen-tts-realtime")
	if len(qwenRealtimeTTS) != 1 || qwenRealtimeTTS[0] != ChannelModelEndpointRealtime {
		t.Fatalf("qwen realtime tts default endpoints = %#v, want realtime", qwenRealtimeTTS)
	}

	qwenTTS := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeAudio, "qwen-tts")
	if len(qwenTTS) != 0 {
		t.Fatalf("qwen tts default endpoints = %#v, want empty", qwenTTS)
	}

	zhipuRealtime := DefaultProviderModelSupportedEndpoints("zhipu", ProviderModelTypeAudio, "glm-realtime-flash")
	if len(zhipuRealtime) != 1 || zhipuRealtime[0] != ChannelModelEndpointRealtime {
		t.Fatalf("zhipu realtime default endpoints = %#v, want realtime", zhipuRealtime)
	}

	qwenImage := DefaultProviderModelSupportedEndpoints("qwen", ProviderModelTypeImage, "qwen-image-2.0")
	if len(qwenImage) != 2 || qwenImage[0] != ChannelModelEndpointImages || qwenImage[1] != ChannelModelEndpointImageEdit {
		t.Fatalf("qwen image default endpoints = %#v, want images+edits", qwenImage)
	}
}

func TestDefaultChannelModelEndpointWithProtocol_ZhipuTextUsesChat(t *testing.T) {
	got := DefaultChannelModelEndpointWithProtocol(ProviderModelTypeText, relaychannel.Zhipu)
	if got != ChannelModelEndpointChat {
		t.Fatalf("zhipu text default endpoint = %q, want %q", got, ChannelModelEndpointChat)
	}
}

func TestNormalizeProviderModelSupportedEndpointsForQwenSpecialModels(t *testing.T) {
	qwenVL := NormalizeProviderModelSupportedEndpointsForModel(
		ProviderModelTypeImage,
		"qwen-vl-max",
		[]string{ChannelModelEndpointResponses, ChannelModelEndpointChat},
	)
	if len(qwenVL) != 1 || qwenVL[0] != ChannelModelEndpointChat {
		t.Fatalf("qwen vl normalized endpoints = %#v, want chat", qwenVL)
	}

	qwenOmni := NormalizeProviderModelSupportedEndpointsForModel(
		ProviderModelTypeAudio,
		"qwen3-omni-flash",
		[]string{ChannelModelEndpointAudio, ChannelModelEndpointChat},
	)
	if len(qwenOmni) != 1 || qwenOmni[0] != ChannelModelEndpointChat {
		t.Fatalf("qwen omni normalized endpoints = %#v, want chat", qwenOmni)
	}

	qwenTTS := NormalizeProviderModelSupportedEndpointsForModel(
		ProviderModelTypeAudio,
		"qwen-tts",
		[]string{ChannelModelEndpointAudio, ChannelModelEndpointChat},
	)
	if len(qwenTTS) != 0 {
		t.Fatalf("qwen tts normalized endpoints = %#v, want empty", qwenTTS)
	}

	qwenAudioTTS, handled := qwenProviderSupportedEndpoints(
		ProviderModelTypeAudio,
		"qwen-audio-3.1-tts-plus",
		[]string{ChannelModelEndpointAudio},
	)
	if !handled || len(qwenAudioTTS) != 0 {
		t.Fatalf("Qwen Audio TTS proprietary models must not be inferred as OpenAI audio/speech endpoints: %#v", qwenAudioTTS)
	}
	qwenAudioTTS = NormalizeProviderModelSupportedEndpointsForModel(
		ProviderModelTypeAudio,
		"qwen-audio-3.1-tts-plus",
		[]string{ChannelModelEndpointAudio, ChannelModelEndpointChat},
	)
	if len(qwenAudioTTS) != 0 {
		t.Fatalf("Qwen Audio TTS unsupported endpoints were not filtered: %#v", qwenAudioTTS)
	}

	qwenEmbedding, handled := qwenProviderSupportedEndpoints(
		ProviderModelTypeEmbedding,
		"qwen3-vl-embedding",
		[]string{ChannelModelEndpointChat, ChannelModelEndpointEmbeddings},
	)
	if len(qwenEmbedding) != 1 || qwenEmbedding[0] != ChannelModelEndpointEmbeddings {
		t.Fatalf("qwen embedding endpoints = %#v, want embeddings", qwenEmbedding)
	}

	qwenImage, handled := qwenProviderSupportedEndpoints(
		ProviderModelTypeImage,
		"qwen-image-2.0",
		[]string{ChannelModelEndpointResponses, ChannelModelEndpointImages, ChannelModelEndpointImageEdit},
	)
	if !handled {
		t.Fatalf("qwen image endpoint rule handled=false, want true")
	}
	if len(qwenImage) != 2 || qwenImage[0] != ChannelModelEndpointImages || qwenImage[1] != ChannelModelEndpointImageEdit {
		t.Fatalf("qwen image normalized endpoints = %#v, want images+edits", qwenImage)
	}
}

func TestOpenAITextProviderModelEndpointCandidatesBackfillsChat(t *testing.T) {
	got := openAITextProviderModelEndpointCandidates(ChannelModelEndpointResponses)
	want := ChannelModelEndpointChat + "," + ChannelModelEndpointResponses
	if got != want {
		t.Fatalf("openAITextProviderModelEndpointCandidates = %q, want %q", got, want)
	}
}

func TestBuildChannelModelEndpointRowsUsesProviderModelCandidates(t *testing.T) {
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
		},
	}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("openai", "gpt-5.4"): {
			ChannelModelEndpointChat,
			ChannelModelEndpointResponses,
		},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(nil, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 2 {
		t.Fatalf("len(got)=%d, want 2", len(got))
	}
	if got[0].Endpoint != ChannelModelEndpointChat {
		t.Fatalf("got[0].Endpoint=%q, want %q", got[0].Endpoint, ChannelModelEndpointChat)
	}
	if got[1].Endpoint != ChannelModelEndpointResponses {
		t.Fatalf("got[1].Endpoint=%q, want %q", got[1].Endpoint, ChannelModelEndpointResponses)
	}
}

func TestBuildChannelModelEndpointRowsUsesMessagesAdapterForOpenAIAggregate(t *testing.T) {
	rows := []ChannelModel{{
		ChannelId: "aggregate", Model: "MiniMax-M4", UpstreamModel: "MiniMax-M4",
		Provider: "minimax", Type: ProviderModelTypeText, Selected: true,
	}}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("minimax", "MiniMax-M4"): {
			ChannelModelEndpointChat,
			ChannelModelEndpointMessages,
			ChannelModelEndpointResponses,
		},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(nil, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 3 {
		t.Fatalf("endpoint count = %d, want 3", len(got))
	}
	for _, row := range got {
		if row.Endpoint == ChannelModelEndpointMessages && row.Adapter != ChannelEndpointAdapterMessages {
			t.Fatalf("Messages endpoint adapter = %q, want %q", row.Adapter, ChannelEndpointAdapterMessages)
		}
		if row.Endpoint != ChannelModelEndpointMessages && row.Adapter != "openai" {
			t.Fatalf("%s endpoint adapter = %q, want openai", row.Endpoint, row.Adapter)
		}
	}
}

func TestBuildChannelModelEndpointRowsPrefersSnapshotProviderModelWhenConfigured(t *testing.T) {
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "qwen3.7-max",
			UpstreamModel: "qwen3.7-max-2026-05-20",
			Provider:      "qwen",
			Type:          ProviderModelTypeText,
			Selected:      true,
		},
	}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("qwen", "qwen3.7-max"): {
			ChannelModelEndpointChat,
		},
		buildProviderModelEndpointKey("qwen", "qwen3.7-max-2026-05-20"): {
			ChannelModelEndpointResponses,
		},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(nil, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 1 {
		t.Fatalf("len(got)=%d, want 1", len(got))
	}
	if got[0].Endpoint != ChannelModelEndpointResponses {
		t.Fatalf("got[0].Endpoint=%q, want %q", got[0].Endpoint, ChannelModelEndpointResponses)
	}
}

func TestFilterChannelsByRequestEndpointUsesPublishedModelUpstreamMapping(t *testing.T) {
	channels := platformChannelCandidates([]*PlatformChannel{{Id: "channel-1"}})
	supportByChannelID := map[string]map[string]map[string]bool{
		"channel-1": {
			"qwen3.7-plus-2026-05-26": {
				ChannelModelEndpointResponses: true,
			},
		},
	}
	upstreamByGroup := map[string]map[string]map[string]string{
		"group-1": {
			"qwen3.7-plus": {
				"channel-1": "qwen3.7-plus-2026-05-26",
			},
		},
	}

	got := filterChannelsByRequestEndpointWithMappings(
		"group-1",
		channels,
		"qwen3.7-plus",
		ChannelModelEndpointResponses,
		supportByChannelID,
		upstreamByGroup,
	)
	if len(got) != 1 || got[0].Id != "channel-1" {
		t.Fatalf("filtered channels = %#v, want channel-1", got)
	}
}

func TestBuildChannelModelEndpointRowsPreservesExistingDisabledEndpointState(t *testing.T) {
	existing := []ChannelModelEndpoint{
		{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: ChannelModelEndpointResponses, Enabled: false},
	}
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
		},
	}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("openai", "gpt-5.4"): {ChannelModelEndpointResponses},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(existing, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 1 {
		t.Fatalf("BuildChannelModelEndpointRows len = %d, want 1", len(got))
	}
	if got[0].Endpoint != ChannelModelEndpointResponses || got[0].Enabled {
		t.Fatalf("responses endpoint = (%q, %t), want (%q, false)", got[0].Endpoint, got[0].Enabled, ChannelModelEndpointResponses)
	}
}

func TestBuildChannelModelEndpointRowsSkipsUnselectedModels(t *testing.T) {
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      false,
		},
	}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("openai", "gpt-5.4"): {
			ChannelModelEndpointChat,
			ChannelModelEndpointResponses,
		},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(nil, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 0 {
		t.Fatalf("len(got)=%d, want 0 for unselected model", len(got))
	}
}

func TestBuildChannelModelEndpointRowsPreservesExistingUpdatedAt(t *testing.T) {
	existing := []ChannelModelEndpoint{
		{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: ChannelModelEndpointResponses, Enabled: true, UpdatedAt: 123},
	}
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
		},
	}
	providerEndpoints := map[string][]string{
		buildProviderModelEndpointKey("openai", "gpt-5.4"): {ChannelModelEndpointResponses},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(existing, rows, providerEndpoints, relaychannel.OpenAI)
	if len(got) != 1 {
		t.Fatalf("BuildChannelModelEndpointRows len = %d, want 1", len(got))
	}
	if got[0].UpdatedAt != 123 {
		t.Fatalf("responses updated_at = %d, want 123", got[0].UpdatedAt)
	}
}

func TestMergeChannelModelEndpointListRowsExplicitOverridesSnapshotState(t *testing.T) {
	snapshotRows := []ChannelModelEndpoint{
		{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: ChannelModelEndpointResponses, Enabled: false, UpdatedAt: 0},
	}
	explicitRows := []ChannelModelEndpoint{
		{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: ChannelModelEndpointResponses, Enabled: true, UpdatedAt: 456},
	}

	got := MergeChannelModelEndpointListRows(snapshotRows, explicitRows)
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	if !got[0].Enabled {
		t.Fatalf("merged enabled = false, want true")
	}
	if got[0].UpdatedAt != 456 {
		t.Fatalf("merged updated_at = %d, want 456", got[0].UpdatedAt)
	}
}

func TestMergeChannelModelEndpointListRowsDropsExplicitOnlyRows(t *testing.T) {
	explicitRows := []ChannelModelEndpoint{
		{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: ChannelModelEndpointChat, Enabled: false, UpdatedAt: 789},
	}

	got := MergeChannelModelEndpointListRows(nil, explicitRows)
	if len(got) != 0 {
		t.Fatalf("len(got) = %d, want 0 for endpoint outside provider baseline", len(got))
	}
}

func TestBuildChannelModelEndpointRowsFallsBackToChannelModelEndpoint(t *testing.T) {
	rows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
			Endpoint:      ChannelModelEndpointResponses,
			Endpoints:     []string{ChannelModelEndpointResponses},
		},
	}

	got := BuildChannelModelEndpointRowsWithProviderEndpoints(nil, rows, nil, relaychannel.OpenAI)
	if len(got) != 1 {
		t.Fatalf("len(got)=%d, want 1 fallback endpoint without provider model endpoint candidates", len(got))
	}
	if got[0].Endpoint != ChannelModelEndpointResponses {
		t.Fatalf("fallback endpoint=%q, want %q", got[0].Endpoint, ChannelModelEndpointResponses)
	}
}

func TestReplaceChannelModelsWithDBSyncsEndpointsWithoutProviderCatalog(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:channel_model_endpoint_fallback?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if err := db.AutoMigrate(&PlatformChannel{}, &ChannelModel{}, &ChannelModelEndpoint{}, &ChannelModelEndpointTestResult{}, &ChannelModelPriceComponent{}, &ProviderModel{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	if err := db.Create(&PlatformChannel{
		Id:       "channel-1",
		Protocol: "openai",
		Name:     "channel-1",
	}).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}

	err = ReplaceChannelModelsWithDB(db, "channel-1", []ChannelModel{
		{
			Model:         "custom-model",
			UpstreamModel: "custom-model",
			Provider:      "custom-provider",
			Type:          ProviderModelTypeText,
			Endpoint:      ChannelModelEndpointResponses,
			Selected:      true,
		},
	})
	if err != nil {
		t.Fatalf("ReplaceChannelModelsWithDB: %v", err)
	}

	endpointRows, err := ListChannelModelEndpointCandidatesByChannelIDWithDB(db, "channel-1", "", "")
	if err != nil {
		t.Fatalf("ListChannelModelEndpointCandidatesByChannelIDWithDB: %v", err)
	}
	if len(endpointRows) != 1 {
		t.Fatalf("len(endpointRows)=%d, want 1 fallback endpoint", len(endpointRows))
	}
	if endpointRows[0].Model != "custom-model" || endpointRows[0].Endpoint != ChannelModelEndpointResponses {
		t.Fatalf("endpoint row = (%q, %q), want custom-model/%s", endpointRows[0].Model, endpointRows[0].Endpoint, ChannelModelEndpointResponses)
	}
}

func TestDisableChannelModelEndpointUpdatesOnlyTarget(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.AutoMigrate(&ChannelModelEndpoint{}); err != nil {
		t.Fatal(err)
	}
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	for _, endpoint := range []string{ChannelModelEndpointChat, ChannelModelEndpointResponses} {
		if err = db.Create(&ChannelModelEndpoint{ChannelId: "channel-1", Model: "gpt-5.4", Endpoint: endpoint, Enabled: true, BaseURL: "https://upstream.example"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []bool{true, false} {
		changed, err := DisableChannelModelRequestEndpointCapabilityWithReason("channel-1", "gpt-5.4", ChannelModelEndpointResponses, "unsupported endpoint", "runtime")
		if changed != want || err != nil {
			t.Fatalf("disable=%v error=%v", changed, err)
		}
	}
	var rows []ChannelModelEndpoint
	if err = db.Order("endpoint").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !rows[0].Enabled || rows[1].Enabled || rows[1].DisabledBy != "runtime" || rows[1].DisabledReason != "unsupported endpoint" || rows[1].BaseURL != "https://upstream.example" {
		t.Fatalf("endpoints after disable: %+v", rows)
	}
}

func TestDisableChannelModelEndpointRefreshesRequestCandidates(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:channel_model_endpoint_runtime_disable?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if err := db.AutoMigrate(
		&PlatformChannel{},
		&ChannelModel{},
		&ChannelModelEndpoint{},
		&ChannelModelEndpointPolicy{},
		&ChannelModelEndpointTestResult{},
		&ChannelModelPriceComponent{},
		&GroupModelChannel{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	channels := []PlatformChannel{
		{Id: "facai-01", Name: "facai-01", Protocol: "openai", Status: ChannelStatusEnabled},
		{Id: "hanbbq-1", Name: "hanbbq-1", Protocol: "openai", Status: ChannelStatusEnabled},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatalf("create channels: %v", err)
	}
	channelModels := []ChannelModel{
		{ChannelId: "facai-01", Model: "gpt-5.5", UpstreamModel: "gpt-5.5", Provider: "openai", Type: ProviderModelTypeText, Selected: true},
		{ChannelId: "hanbbq-1", Model: "gpt-5.5", UpstreamModel: "gpt-5.5", Provider: "openai", Type: ProviderModelTypeText, Selected: true},
	}
	if err := db.Create(&channelModels).Error; err != nil {
		t.Fatalf("create channel models: %v", err)
	}
	endpoints := []ChannelModelEndpoint{
		{ChannelId: "facai-01", Model: "gpt-5.5", Endpoint: ChannelModelEndpointResponses, Enabled: true},
		{ChannelId: "hanbbq-1", Model: "gpt-5.5", Endpoint: ChannelModelEndpointResponses, Enabled: true},
	}
	if err := db.Create(&endpoints).Error; err != nil {
		t.Fatalf("create channel model endpoints: %v", err)
	}
	if err := db.Create(&[]GroupModelChannel{
		{Group: "default", Model: "gpt-5.5", ChannelId: "facai-01", UpstreamModel: "gpt-5.5", Provider: "openai"},
		{Group: "default", Model: "gpt-5.5", ChannelId: "hanbbq-1", UpstreamModel: "gpt-5.5", Provider: "openai"},
	}).Error; err != nil {
		t.Fatalf("create group model channels: %v", err)
	}

	originalDB := DB
	originalMemoryCacheEnabled := config.MemoryCacheEnabled
	DB = db
	config.MemoryCacheEnabled = true
	InitChannelCache()
	t.Cleanup(func() {
		DB = originalDB
		config.MemoryCacheEnabled = originalMemoryCacheEnabled
		if originalDB != nil && originalMemoryCacheEnabled {
			InitChannelCache()
		}
	})

	before, err := CacheListSatisfiedChannelsForRequest("default", "gpt-5.5", "/v1/responses")
	if err != nil {
		t.Fatalf("list request candidates before disable: %v", err)
	}
	if len(before) != 2 {
		t.Fatalf("request candidates before disable = %d, want 2", len(before))
	}

	disabled, err := DisableChannelModelRequestEndpointCapabilityWithReason(
		"facai-01",
		"gpt-5.5",
		"/v1/responses",
		"上游额度不足",
		"runtime",
	)
	if err != nil {
		t.Fatalf("disable channel model endpoint: %v", err)
	}
	if !disabled {
		t.Fatal("disable channel model endpoint = false, want true")
	}

	var disabledRow ChannelModelEndpoint
	if err := db.Where("channel_id = ? AND model = ? AND endpoint = ?", "facai-01", "gpt-5.5", ChannelModelEndpointResponses).First(&disabledRow).Error; err != nil {
		t.Fatalf("load disabled endpoint row: %v", err)
	}
	if disabledRow.Enabled || disabledRow.DisabledBy != "runtime" || disabledRow.DisabledAt == 0 {
		t.Fatalf("disabled endpoint metadata = %+v, want runtime disabled row", disabledRow)
	}

	after, err := CacheListSatisfiedChannelsForRequest("default", "gpt-5.5", "/v1/responses")
	if err != nil {
		t.Fatalf("list request candidates after disable: %v", err)
	}
	if len(after) != 1 || after[0].Id != "hanbbq-1" {
		t.Fatalf("request candidates after disable = %#v, want only hanbbq-1", channelIDsForTest(after))
	}

	selected, stats, err := CacheSelectRandomSatisfiedChannelForRequestExcluding("default", "gpt-5.5", "/v1/responses", false, nil)
	if err != nil {
		t.Fatalf("select request candidate after disable: %v", err)
	}
	if selected == nil || selected.Id != "hanbbq-1" {
		t.Fatalf("selected request candidate = %v, want hanbbq-1 (stats=%+v)", selected, stats)
	}
}

func channelIDsForTest(channels []*ChannelCandidate) []string {
	ids := make([]string, 0, len(channels))
	for _, channel := range channels {
		if channel != nil {
			ids = append(ids, channel.Id)
		}
	}
	return ids
}

func TestNormalizeRequestedChannelModelEndpointMessagesMapsToMessages(t *testing.T) {
	if got := NormalizeRequestedChannelModelEndpoint("/v1/messages"); got != ChannelModelEndpointMessages {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/v1/messages)=%q, want %q", got, ChannelModelEndpointMessages)
	}
	if got := NormalizeRequestedChannelModelEndpoint("/api/v1/public/messages"); got != ChannelModelEndpointMessages {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/api/v1/public/messages)=%q, want %q", got, ChannelModelEndpointMessages)
	}
}

func TestNormalizeRequestedChannelModelEndpointRealtimeMapsToRealtime(t *testing.T) {
	if got := NormalizeRequestedChannelModelEndpoint("/v1/realtime"); got != ChannelModelEndpointRealtime {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/v1/realtime)=%q, want %q", got, ChannelModelEndpointRealtime)
	}
	if got := NormalizeRequestedChannelModelEndpoint("/api/v1/public/realtime"); got != ChannelModelEndpointRealtime {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/api/v1/public/realtime)=%q, want %q", got, ChannelModelEndpointRealtime)
	}
}

func TestNormalizeRequestedChannelModelEndpointEmbeddingsMapsToEmbeddings(t *testing.T) {
	if got := NormalizeRequestedChannelModelEndpoint("/v1/embeddings"); got != ChannelModelEndpointEmbeddings {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/v1/embeddings)=%q, want %q", got, ChannelModelEndpointEmbeddings)
	}
	if got := NormalizeRequestedChannelModelEndpoint("/api/v1/public/embeddings"); got != ChannelModelEndpointEmbeddings {
		t.Fatalf("NormalizeRequestedChannelModelEndpoint(/api/v1/public/embeddings)=%q, want %q", got, ChannelModelEndpointEmbeddings)
	}
}

func TestIsChannelModelRequestEndpointSupportedByEndpointMapNoBridgeCompatibility(t *testing.T) {
	endpointMap := map[string]bool{
		ChannelModelEndpointResponses: true,
	}
	if supported, explicit := IsChannelModelRequestEndpointSupportedByEndpointMap(endpointMap, ChannelModelEndpointChat); !explicit || supported {
		t.Fatalf("chat request support via responses endpoint = (%t, %t), want (false, true)", supported, explicit)
	}
	if supported, explicit := IsChannelModelRequestEndpointSupportedByEndpointMap(endpointMap, ChannelModelEndpointMessages); !explicit || supported {
		t.Fatalf("messages request support via responses endpoint = (%t, %t), want (false, true)", supported, explicit)
	}
}

func TestReplaceChannelModelsWithDBSyncsEndpointsFromStoredRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if err := db.AutoMigrate(
		&PlatformChannel{},
		&ChannelModel{},
		&ChannelModelEndpoint{},
		&ChannelModelEndpointTestResult{},
		&ChannelModelPriceComponent{},
		&ProviderModel{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	if err := db.Create(&PlatformChannel{
		Id:       "channel-1",
		Protocol: "openai",
		Name:     "channel-1",
	}).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}

	if err := db.Create(&ProviderModel{
		Provider:           "openai",
		Model:              "gpt-5.4",
		Tags:               ProviderModelTypeText,
		Status:             ProviderModelStatusActive,
		SupportedEndpoints: ChannelModelEndpointChat + "," + ChannelModelEndpointResponses,
	}).Error; err != nil {
		t.Fatalf("create provider model gpt-5.4: %v", err)
	}
	if err := db.Create(&ProviderModel{
		Provider:           "openai",
		Model:              "gpt-5.4-nano",
		Tags:               ProviderModelTypeText,
		Status:             ProviderModelStatusActive,
		SupportedEndpoints: ChannelModelEndpointChat + "," + ChannelModelEndpointResponses,
	}).Error; err != nil {
		t.Fatalf("create provider model gpt-5.4-nano: %v", err)
	}

	initialRows := []ChannelModel{
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
			SortOrder:     1,
		},
		{
			ChannelId:     "channel-1",
			Model:         "gpt-5.4-nano",
			UpstreamModel: "gpt-5.4-nano",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
			SortOrder:     2,
		},
	}
	if err := db.Create(&initialRows).Error; err != nil {
		t.Fatalf("create initial channel models: %v", err)
	}
	if err := db.Create(&[]ChannelModelEndpoint{
		{
			ChannelId: "channel-1",
			Model:     "gpt-5.4",
			Endpoint:  ChannelModelEndpointChat,
			Enabled:   true,
		},
		{
			ChannelId: "channel-1",
			Model:     "gpt-5.4",
			Endpoint:  ChannelModelEndpointResponses,
		},
		{
			ChannelId: "channel-1",
			Model:     "gpt-5.4-nano",
			Endpoint:  ChannelModelEndpointChat,
			Enabled:   true,
		},
		{
			ChannelId: "channel-1",
			Model:     "gpt-5.4-nano",
			Endpoint:  ChannelModelEndpointResponses,
			Enabled:   true,
		},
	}).Error; err != nil {
		t.Fatalf("create initial channel endpoints: %v", err)
	}
	if err := db.Model(&ChannelModelEndpoint{}).
		Where("channel_id = ? AND model = ? AND endpoint = ?", "channel-1", "gpt-5.4", ChannelModelEndpointResponses).
		Update("enabled", false).Error; err != nil {
		t.Fatalf("set initial disabled endpoint: %v", err)
	}

	updatedRows := []ChannelModel{
		{
			Model:         "gpt-5.4",
			UpstreamModel: "gpt-5.4",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      true,
			SortOrder:     1,
		},
		{
			Model:         "gpt-5.4-nano",
			UpstreamModel: "gpt-5.4-nano",
			Provider:      "openai",
			Type:          ProviderModelTypeText,
			Selected:      false,
			SortOrder:     2,
		},
	}
	if err := ReplaceChannelModelsWithDB(db, "channel-1", updatedRows); err != nil {
		t.Fatalf("ReplaceChannelModelsWithDB: %v", err)
	}

	endpointRows, err := listChannelModelEndpointRowsByChannelIDWithDB(db, "channel-1")
	if err != nil {
		t.Fatalf("listChannelModelEndpointRowsByChannelIDWithDB: %v", err)
	}
	if len(endpointRows) != 2 {
		t.Fatalf("len(endpointRows)=%d, want 2 endpoints preserved for selected model only", len(endpointRows))
	}

	got := map[string]bool{}
	for _, row := range endpointRows {
		if row.Model != "gpt-5.4" {
			t.Fatalf("unexpected endpoint row model=%q, want only gpt-5.4", row.Model)
		}
		got[row.Endpoint] = row.Enabled
	}
	if enabled, ok := got[ChannelModelEndpointChat]; !ok || !enabled {
		t.Fatalf("chat endpoint = (%t, %t), want (true, true)", enabled, ok)
	}
	if enabled, ok := got[ChannelModelEndpointResponses]; !ok || enabled {
		t.Fatalf("responses endpoint = (%t, %t), want (false, true)", enabled, ok)
	}
}

func TestParseChannelEndpointParametersRejectsInvalidConfiguration(t *testing.T) {
	for _, raw := range []string{`[]`, `1`, `null`, `"value"`, `{"model":"wrong"}`, `{"stream":false}`, `{"Stream":true}`, `{"stream_options":{"include_usage":false}}`, `{" provider ":"wrong"}`, `{"":true}`} {
		if _, err := ParseChannelEndpointParameters(raw); err == nil {
			t.Errorf("accepted invalid parameters %s", raw)
		}
	}
}

func TestParseChannelEndpointHeadersRejectsInvalidConfiguration(t *testing.T) {
	for _, raw := range []string{
		`[]`, `null`, `{"X-Test":1}`, `{"X-Test":null}`, `{"X-Test":{}}`,
		`{"X-Test":"first","x-test":"second"}`, `{"Bad Header":"value"}`, `{"X-Test":"value\r\nX-Injected: value"}`,
		`{"Authorization":"secret"}`, `{"Proxy-Authorization":"secret"}`, `{"X-Goog-Api-Key":"secret"}`,
		`{"Host":"example.com"}`, `{"Content-Type":"text/plain"}`, `{"Accept":"application/json"}`,
		`{"Content-Length":"5"}`, `{"Transfer-Encoding":"chunked"}`, `{"Connection":"close"}`,
	} {
		if _, err := ParseChannelEndpointHeaders(raw); err == nil {
			t.Errorf("accepted invalid headers %s", raw)
		}
	}
}

func TestIsChannelModelEndpointRouteSupportedWithBinding(t *testing.T) {
	binding := ChannelModelEndpoint{Endpoint: ChannelModelEndpointMessages, Adapter: ChannelEndpointAdapterMessages}
	if !IsChannelModelEndpointRouteSupportedWithBinding(ProviderModelTypeText, ChannelModelEndpointMessages, binding) {
		t.Fatal("explicit Messages binding rejected for aggregate channel")
	}
	for _, modelType := range []string{ProviderModelTypeEmbedding, ProviderModelTypeAudio, ProviderModelTypeImage} {
		if IsChannelModelEndpointRouteSupportedWithBinding(modelType, ChannelModelEndpointMessages, binding) {
			t.Fatalf("accepted Messages for %s", modelType)
		}
	}
	binding.Adapter = "unknown"
	if IsChannelModelEndpointRouteSupportedWithBinding(ProviderModelTypeText, ChannelModelEndpointMessages, binding) {
		t.Fatal("invalid adapter fell back to channel default")
	}
}

func TestFindSelectedChannelModelConfigPrefersLogicalIdentity(t *testing.T) {
	rows := []ChannelModel{
		{Model: "other", UpstreamModel: "requested", Selected: true},
		{Model: "requested", UpstreamModel: "native", Selected: true},
	}
	for _, candidates := range [][]string{{"requested", "native"}, {"native"}} {
		row, ok := FindSelectedChannelModelConfig(rows, candidates...)
		if !ok || row.Model != "requested" {
			t.Fatalf("selected %+v for %v", row, candidates)
		}
	}
}

func TestCacheEndpointBaseURLUsesTheSelectedBinding(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&ChannelModelEndpoint{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldCache := DB, config.MemoryCacheEnabled
	channelSyncLock.RLock()
	oldBindings := channel2model2endpointBinding
	channelSyncLock.RUnlock()
	DB = db
	t.Cleanup(func() {
		DB, config.MemoryCacheEnabled = oldDB, oldCache
		channelSyncLock.Lock()
		channel2model2endpointBinding = oldBindings
		channelSyncLock.Unlock()
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	rows := []ChannelModelEndpoint{
		{ChannelId: "aggregate", Model: "logical", Endpoint: ChannelModelEndpointChat},
		{ChannelId: "aggregate", Model: "native", Endpoint: ChannelModelEndpointChat, BaseURL: "https://other.example"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	channelSyncLock.Lock()
	channel2model2endpointBinding = buildChannelModelEndpointBindingCache(rows)
	channelSyncLock.Unlock()
	for _, mode := range []struct {
		name        string
		memoryCache bool
	}{
		{name: "database", memoryCache: false},
		{name: "memory cache", memoryCache: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			config.MemoryCacheEnabled = mode.memoryCache
			if got := CacheGetChannelModelEndpointBaseURL("aggregate", ChannelModelEndpointChat, "logical", "native"); got != "" {
				t.Fatalf("another binding supplied the base URL: %s", got)
			}
			if got := CacheGetChannelModelEndpointBaseURL("aggregate", ChannelModelEndpointChat, "native"); got != "https://other.example" {
				t.Fatalf("base URL = %s", got)
			}
		})
	}
}
