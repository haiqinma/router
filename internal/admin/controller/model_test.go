package controller

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/common/helper"
	"github.com/yeying-community/router/internal/admin/healthtrend"
	"github.com/yeying-community/router/internal/admin/model"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestOpenRouterPricingConvertsPerThousandTokens(t *testing.T) {
	pricing := openRouterPricing(model.ProviderModelDetail{InputPrice: 2.5, OutputPrice: 10, PriceUnit: "per_1k_tokens"})
	if pricing == nil || pricing.Prompt != "0.0025" || pricing.Completion != "0.01" {
		t.Fatalf("unexpected pricing: %#v", pricing)
	}
}

func TestLoadProviderModelLifecycleMapUsesOfficialCatalogStatus(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.ProviderModel{}); err != nil {
		t.Fatalf("migrate provider models: %v", err)
	}
	if err := db.Create(&model.ProviderModel{Provider: "openai", Model: "gpt-5.4", Status: model.ProviderModelStatusDeprecated}).Error; err != nil {
		t.Fatalf("create provider model: %v", err)
	}
	originalDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = originalDB })
	got, err := loadProviderModelLifecycleMap(map[string]string{"gpt-5.4": "openai"}, []string{"gpt-5.4", "gpt-5.5"})
	if err != nil {
		t.Fatalf("load lifecycle map: %v", err)
	}
	if got["gpt-5.4"] != model.ProviderModelStatusDeprecated || got["gpt-5.5"] != model.ProviderModelStatusActive {
		t.Fatalf("lifecycle map = %#v", got)
	}
	encoded, err := json.Marshal(UserModelStatusItem{Model: "gpt-5.4", LifecycleStatus: got["gpt-5.4"], HealthLevel: "unknown"})
	if err != nil {
		t.Fatalf("marshal model status item: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("unmarshal model status item: %v", err)
	}
	if _, ok := payload["status"]; ok {
		t.Fatalf("ambiguous status field should not be returned: %s", encoded)
	}
}

func TestOpenRouterCapabilitiesMergeEndpoints(t *testing.T) {
	architecture, parameters := openRouterCapabilities(&model.ProviderModelSpecification{Endpoints: map[string]model.ProviderModelEndpointSpecification{
		"/v1/chat/completions": {InputModalities: []string{"text", "image"}, OutputModalities: []string{"text"}, Parameters: map[string]model.ProviderModelParameterSpecification{"tools": {Type: "array"}}},
		"/v1/responses":        {InputModalities: []string{"text"}, OutputModalities: []string{"text", "audio"}, Parameters: map[string]model.ProviderModelParameterSpecification{"reasoning": {Type: "object"}}},
	}})
	if architecture == nil || len(architecture.InputModalities) != 2 || len(architecture.OutputModalities) != 2 {
		t.Fatalf("unexpected architecture: %#v", architecture)
	}
	if len(parameters) != 2 || parameters[0] != "reasoning" || parameters[1] != "tools" {
		t.Fatalf("unexpected parameters: %#v", parameters)
	}
}

func TestAddPersonalChannelModelsToRequest(t *testing.T) {
	resolved := requestAvailableModels{
		ModelNames: []string{"community-model"},
		ProviderByModel: map[string]string{
			"community-model": "openai",
		},
		SourceGroupsByModel: map[string][]string{
			"community-model": {"community"},
		},
	}
	connections := []model.PersonalChannel{
		{
			Protocol: "openai",
			Models:   []string{"personal-openai", "not-in-token"},
			Status:   model.PersonalChannelStatusEnabled,
		},
		{
			Protocol: "anthropic",
			Models:   []string{"personal-claude"},
			Status:   model.PersonalChannelStatusEnabled,
		},
		{
			Protocol: "openai",
			Models:   []string{"disabled-model"},
			Status:   model.PersonalChannelStatusDisabled,
		},
	}

	got := addPersonalChannelModels(resolved, connections, []string{"personal-openai", "personal-claude"})
	if len(got.ModelNames) != 3 {
		t.Fatalf("model names = %#v, want community and two allowed personal models", got.ModelNames)
	}
	if got.ProviderByModel["personal-openai"] != "openai" {
		t.Fatalf("personal-openai provider = %q, want openai", got.ProviderByModel["personal-openai"])
	}
	if got.ProviderByModel["personal-claude"] != "anthropic" {
		t.Fatalf("personal-claude provider = %q, want anthropic", got.ProviderByModel["personal-claude"])
	}
	if endpoints := got.PersonalEndpointsByModel["personal-openai"]; len(endpoints) != 1 || endpoints[0] != model.ChannelModelEndpointResponses {
		t.Fatalf("personal-openai endpoints = %#v, want responses", endpoints)
	}
	if endpoints := got.PersonalEndpointsByModel["personal-claude"]; len(endpoints) != 1 || endpoints[0] != model.ChannelModelEndpointMessages {
		t.Fatalf("personal-claude endpoints = %#v, want messages", endpoints)
	}
	if _, exists := got.ProviderByModel["disabled-model"]; exists {
		t.Fatal("disabled personal model was included")
	}
	if _, exists := got.ProviderByModel["not-in-token"]; exists {
		t.Fatal("personal model outside token scope was included")
	}
}

func TestLoadRequestSupportedEndpointsUsesPersonalProtocolWithoutGroup(t *testing.T) {
	original := loadGroupModelSupportedEndpointsFn
	calls := 0
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		calls++
		return nil, nil
	}
	t.Cleanup(func() { loadGroupModelSupportedEndpointsFn = original })

	resolved := requestAvailableModels{
		ModelNames:          []string{"personal-model"},
		SourceGroupsByModel: map[string][]string{},
		PersonalEndpointsByModel: map[string][]string{
			"personal-model": {model.ChannelModelEndpointResponses},
		},
	}
	got, err := loadRequestSupportedEndpoints(resolved)
	if err != nil {
		t.Fatalf("loadRequestSupportedEndpoints returned error: %v", err)
	}
	if calls != 0 {
		t.Fatalf("group endpoint lookup calls = %d, want 0", calls)
	}
	if endpoints := got["personal-model"]; len(endpoints) != 1 || endpoints[0] != model.ChannelModelEndpointResponses {
		t.Fatalf("personal-model endpoints = %#v, want responses", endpoints)
	}
}

func TestPersonalProviderEndpointsMatchRuntimeChannelDefaults(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		model    string
		want     string
	}{
		{name: "OpenAI text model", protocol: "openai", model: "gpt-5.6-sol", want: model.ChannelModelEndpointResponses},
		{name: "Anthropic text model", protocol: "anthropic", model: "claude-sonnet-4-6", want: model.ChannelModelEndpointMessages},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got := personalProviderEndpoints(testCase.protocol, testCase.model)
			if len(got) != 1 || got[0] != testCase.want {
				t.Fatalf("personalProviderEndpoints() = %#v, want [%s]", got, testCase.want)
			}
		})
	}
}

func TestBuildOpenAIModelsForRequestOwnedByFromProviderStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4,claude-sonnet-4-6")

	original := loadGroupModelProvidersFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{
			"gpt-5.4":           "openai",
			"claude-sonnet-4-6": "anthropic",
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {"/v1/responses", "/v1/chat/completions"},
			"claude-sonnet-4-6": {"/v1/messages"},
		}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {"text", "tool_calling"},
			"claude-sonnet-4-6": {"text"},
		}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{
			"gpt-5.4": {
				Version: 1,
				Endpoints: map[string]model.ProviderModelEndpointSpecification{
					model.ChannelModelEndpointResponses: {
						InputModalities:  []string{"text"},
						OutputModalities: []string{"text"},
					},
				},
			},
		}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	items, itemMap, err := buildOpenAIModelsForRequest(c)
	if err != nil {
		t.Fatalf("buildOpenAIModelsForRequest returned error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items length = %d, want 2", len(items))
	}
	if got := itemMap["gpt-5.4"].OwnedBy; got != "openai" {
		t.Fatalf("gpt-5.4 owned_by = %q, want %q", got, "openai")
	}
	if got := itemMap["claude-sonnet-4-6"].OwnedBy; got != "anthropic" {
		t.Fatalf("claude-sonnet-4-6 owned_by = %q, want %q", got, "anthropic")
	}
	if got := itemMap["gpt-5.4"].SupportedEndpoints; len(got) != 2 || got[0] != "/v1/chat/completions" || got[1] != "/v1/responses" {
		t.Fatalf("gpt-5.4 supported_endpoints = %#v, want [/v1/chat/completions /v1/responses]", got)
	}
	if got := itemMap["claude-sonnet-4-6"].SupportedEndpoints; len(got) != 1 || got[0] != "/v1/messages" {
		t.Fatalf("claude-sonnet-4-6 supported_endpoints = %#v, want [/v1/messages]", got)
	}
	if got := itemMap["gpt-5.4"].Tags; len(got) != 2 || got[0] != "text" || got[1] != "tool_calling" {
		t.Fatalf("gpt-5.4 tags = %#v, want [text tool_calling]", got)
	}
	if itemMap["gpt-5.4"].Specification == nil {
		t.Fatal("expected gpt-5.4 specification to be included")
	}
}

func TestBuildOpenAIModelsForRequestFailsWhenProviderMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4,claude-sonnet-4-6")

	original := loadGroupModelProvidersFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{
			"gpt-5.4": "openai",
		}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	_, _, err := buildOpenAIModelsForRequest(c)
	if err == nil {
		t.Fatalf("expected error when provider mapping missing")
	}
}

func TestListModelsOwnedByUsesProviderStats(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4,claude-sonnet-4-6")

	original := loadGroupModelProvidersFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{
			"gpt-5.4":           "openai",
			"claude-sonnet-4-6": "anthropic",
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {"/v1/chat/completions", "/v1/responses"},
			"claude-sonnet-4-6": {"/v1/messages"},
		}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {"text", "tool_calling"},
			"claude-sonnet-4-6": {"text"},
		}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{
			"claude-sonnet-4-6": {
				Version: 1,
				Endpoints: map[string]model.ProviderModelEndpointSpecification{
					model.ChannelModelEndpointMessages: {
						InputModalities:  []string{"text"},
						OutputModalities: []string{"text"},
					},
				},
			},
		}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	ListModels(c)
	if recorder.Code != 200 {
		t.Fatalf("status code = %d, want 200", recorder.Code)
	}

	payload := struct {
		Object string         `json:"object"`
		Data   []OpenAIModels `json:"data"`
	}{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	if payload.Object != "list" {
		t.Fatalf("object = %q, want %q", payload.Object, "list")
	}
	if len(payload.Data) != 2 {
		t.Fatalf("data length = %d, want 2", len(payload.Data))
	}
	ownedBy := map[string]string{}
	for _, item := range payload.Data {
		ownedBy[item.Id] = item.OwnedBy
	}
	if got := ownedBy["gpt-5.4"]; got != "openai" {
		t.Fatalf("gpt-5.4 owned_by = %q, want %q", got, "openai")
	}
	if got := ownedBy["claude-sonnet-4-6"]; got != "anthropic" {
		t.Fatalf("claude-sonnet-4-6 owned_by = %q, want %q", got, "anthropic")
	}
	supportedEndpoints := map[string][]string{}
	tagsByModel := map[string][]string{}
	for _, item := range payload.Data {
		supportedEndpoints[item.Id] = item.SupportedEndpoints
		tagsByModel[item.Id] = item.Tags
	}
	if got := supportedEndpoints["gpt-5.4"]; len(got) != 2 || got[0] != "/v1/chat/completions" || got[1] != "/v1/responses" {
		t.Fatalf("gpt-5.4 supported_endpoints = %#v, want [/v1/chat/completions /v1/responses]", got)
	}
	if got := supportedEndpoints["claude-sonnet-4-6"]; len(got) != 1 || got[0] != "/v1/messages" {
		t.Fatalf("claude-sonnet-4-6 supported_endpoints = %#v, want [/v1/messages]", got)
	}
	if got := tagsByModel["gpt-5.4"]; len(got) != 2 || got[0] != "text" || got[1] != "tool_calling" {
		t.Fatalf("gpt-5.4 tags = %#v, want [text tool_calling]", got)
	}
	for _, item := range payload.Data {
		if item.Id == "claude-sonnet-4-6" && item.Specification == nil {
			t.Fatal("expected claude-sonnet-4-6 specification in list payload")
		}
	}
}

func TestListModelsUsesAllUserEntitlementSourcesForUnscopedToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.Id, "user-1")

	originalEntitlements := buildRequestUserEntitlementModelsFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	buildRequestUserEntitlementModelsFn = func(ctx context.Context, userID string) (model.UserEntitlementModelsPayload, error) {
		return model.UserEntitlementModelsPayload{
			Models: []string{"qwen3-coder-next", "gpt-5.4"},
			Items: []model.UserAvailableModel{
				{
					Model:    "qwen3-coder-next",
					Provider: "qwen",
					Sources: []model.UserEntitlementModelSource{
						{SourceType: model.UserEntitlementSourcePackage, SourceID: "sub-qwen", GroupID: "group-qwen", Provider: "qwen", Priority: 10},
					},
				},
				{
					Model:    "gpt-5.4",
					Provider: "openai",
					Sources: []model.UserEntitlementModelSource{
						{SourceType: model.UserEntitlementSourcePackage, SourceID: "sub-openai", GroupID: "group-openai", Provider: "openai", Priority: 10},
					},
				},
			},
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		switch groupID {
		case "group-qwen":
			return map[string][]string{"qwen3-coder-next": {model.ChannelModelEndpointResponses}}, nil
		case "group-openai":
			return map[string][]string{"gpt-5.4": {model.ChannelModelEndpointChat, model.ChannelModelEndpointResponses}}, nil
		default:
			return map[string][]string{}, nil
		}
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"qwen3-coder-next": {"text"},
			"gpt-5.4":          {"text", "tool_calling"},
		}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{}, nil
	}
	t.Cleanup(func() {
		buildRequestUserEntitlementModelsFn = originalEntitlements
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	ListModels(c)
	if recorder.Code != 200 {
		t.Fatalf("status code = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	payload := struct {
		Object string         `json:"object"`
		Data   []OpenAIModels `json:"data"`
	}{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	if len(payload.Data) != 2 {
		t.Fatalf("data length = %d, want 2", len(payload.Data))
	}
	ownedBy := map[string]string{}
	for _, item := range payload.Data {
		ownedBy[item.Id] = item.OwnedBy
	}
	if got := ownedBy["qwen3-coder-next"]; got != "qwen" {
		t.Fatalf("qwen3-coder-next owned_by = %q, want qwen", got)
	}
	if got := ownedBy["gpt-5.4"]; got != "openai" {
		t.Fatalf("gpt-5.4 owned_by = %q, want openai", got)
	}
}

func TestListModelsIntersectsTokenScopeWithUserEntitlements(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.Id, "user-1")
	c.Set(ctxkey.AvailableModels, "qwen3-coder-next")

	originalEntitlements := buildRequestUserEntitlementModelsFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	buildRequestUserEntitlementModelsFn = func(ctx context.Context, userID string) (model.UserEntitlementModelsPayload, error) {
		return model.UserEntitlementModelsPayload{
			Models: []string{"qwen3-coder-next", "gpt-5.4"},
			Items: []model.UserAvailableModel{
				{
					Model:    "qwen3-coder-next",
					Provider: "qwen",
					Sources: []model.UserEntitlementModelSource{
						{SourceType: model.UserEntitlementSourcePackage, SourceID: "sub-qwen", GroupID: "group-qwen", Provider: "qwen", Priority: 10},
					},
				},
				{
					Model:    "gpt-5.4",
					Provider: "openai",
					Sources: []model.UserEntitlementModelSource{
						{SourceType: model.UserEntitlementSourcePackage, SourceID: "sub-openai", GroupID: "group-openai", Provider: "openai", Priority: 10},
					},
				},
			},
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{"qwen3-coder-next": {model.ChannelModelEndpointResponses}}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{}, nil
	}
	t.Cleanup(func() {
		buildRequestUserEntitlementModelsFn = originalEntitlements
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	ListModels(c)
	if recorder.Code != 200 {
		t.Fatalf("status code = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	payload := struct {
		Data []OpenAIModels `json:"data"`
	}{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	if len(payload.Data) != 1 {
		t.Fatalf("data length = %d, want 1", len(payload.Data))
	}
	if got := payload.Data[0].Id; got != "qwen3-coder-next" {
		t.Fatalf("model id = %q, want qwen3-coder-next", got)
	}
}

func TestListModelsScopesPersonalConnectionsToTheTokenOwner(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	if err := db.AutoMigrate(&model.PersonalChannel{}, &model.PersonalDefaultGroup{}, &model.PersonalChannelModelRoute{}); err != nil {
		t.Fatal(err)
	}
	connections := []model.PersonalChannel{
		{Id: "a", UserId: "owner", Status: model.PersonalChannelStatusEnabled,
			Protocol: "anthropic", ModelsJSON: `["claude-sonnet-4-6","another-model"]`},
		{Id: "b", UserId: "other-owner", Status: model.PersonalChannelStatusEnabled,
			Protocol: "openai", ModelsJSON: `["other-owner-model"]`},
		{Id: "c", UserId: "owner", Status: model.PersonalChannelStatusDisabled,
			Protocol: "openai", ModelsJSON: `["disabled-model"]`},
	}
	if err := db.Create(&connections).Error; err != nil {
		t.Fatal(err)
	}
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	for _, owner := range []string{"owner", "other-owner"} {
		if err := model.SetPersonalDefaultGroupEnabled(owner, true); err != nil {
			t.Fatal(err)
		}
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.Id, "owner")
	c.Set(ctxkey.AvailableModels, "claude-sonnet-4-6,other-owner-model,disabled-model")
	c.Set(ctxkey.PersonalRoutePolicy, model.PersonalRoutePolicyPersonalOnly)

	ListModels(c)
	if recorder.Code != 200 {
		t.Fatalf("status code = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	payload := struct {
		Data []OpenAIModels `json:"data"`
	}{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data) != 1 || payload.Data[0].Id != "claude-sonnet-4-6" ||
		payload.Data[0].OwnedBy != "anthropic" ||
		len(payload.Data[0].SupportedEndpoints) != 1 ||
		payload.Data[0].SupportedEndpoints[0] != model.ChannelModelEndpointMessages {
		t.Fatalf("unexpected personal model catalog: %#v", payload.Data)
	}
}

func TestListGroupModelSupportedEndpointsUsesUpstreamModelMapping(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&model.PlatformChannel{},
		&model.ChannelModel{},
		&model.GroupModelChannel{},
		&model.ChannelModelEndpoint{},
		&model.ChannelModelEndpointPolicy{},
		&model.ChannelModelEndpointTestResult{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	channel := model.PlatformChannel{
		Id:       "channel-1",
		Name:     "qwen-lx",
		Protocol: "qwen",
		Status:   model.ChannelStatusEnabled,
	}
	if err := db.Create(&channel).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if err := db.Create(&model.GroupModelChannel{
		Group:         "group-1",
		Model:         "qwen3.7-plus",
		ChannelId:     "channel-1",
		UpstreamModel: "qwen3.7-plus-2026-05-26",
		Provider:      "qwen",
	}).Error; err != nil {
		t.Fatalf("create group model channel: %v", err)
	}
	if err := db.Create(&[]model.ChannelModelEndpoint{
		{
			ChannelId: "channel-1",
			Model:     "qwen3.7-plus",
			Endpoint:  model.ChannelModelEndpointChat,
			Enabled:   false,
		},
		{
			ChannelId: "channel-1",
			Model:     "qwen3.7-plus",
			Endpoint:  model.ChannelModelEndpointResponses,
			Enabled:   false,
		},
		{
			ChannelId: "channel-1",
			Model:     "qwen3.7-plus-2026-05-26",
			Endpoint:  model.ChannelModelEndpointChat,
			Enabled:   true,
		},
		{
			ChannelId: "channel-1",
			Model:     "qwen3.7-plus-2026-05-26",
			Endpoint:  model.ChannelModelEndpointResponses,
			Enabled:   true,
		},
	}).Error; err != nil {
		t.Fatalf("create channel endpoints: %v", err)
	}

	originalDB := model.DB
	originalMemoryCacheEnabled := config.MemoryCacheEnabled
	model.DB = db
	config.MemoryCacheEnabled = true
	model.InitChannelCache()
	t.Cleanup(func() {
		model.DB = originalDB
		config.MemoryCacheEnabled = originalMemoryCacheEnabled
		if originalDB != nil && originalMemoryCacheEnabled {
			model.InitChannelCache()
		}
	})

	endpointsByModel, err := listGroupModelSupportedEndpoints("group-1", []string{"qwen3.7-plus"})
	if err != nil {
		t.Fatalf("listGroupModelSupportedEndpoints returned error: %v", err)
	}
	got := endpointsByModel["qwen3.7-plus"]
	if len(got) != 2 || got[0] != model.ChannelModelEndpointChat || got[1] != model.ChannelModelEndpointResponses {
		t.Fatalf("supported endpoints = %#v, want [%s %s]", got, model.ChannelModelEndpointChat, model.ChannelModelEndpointResponses)
	}
}

func TestListModelsFailsWhenProviderMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4")

	original := loadGroupModelProvidersFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	ListModels(c)
	if recorder.Code != 400 {
		t.Fatalf("status code = %d, want 400", recorder.Code)
	}
	payload := map[string]any{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	if _, ok := payload["error"]; !ok {
		t.Fatalf("expected error field in payload, got %v", payload)
	}
}

func TestRetrieveModelSharesListOwnedByLogic(t *testing.T) {
	gin.SetMode(gin.TestMode)

	original := loadGroupModelProvidersFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalSpecifications := loadProviderModelSpecificationsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{
			"gpt-5.4": "openai",
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4": {"/v1/responses"},
		}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4": {"text", "reasoning"},
		}, nil
	}
	loadProviderModelSpecificationsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string]*model.ProviderModelSpecification, error) {
		return map[string]*model.ProviderModelSpecification{
			"gpt-5.4": {
				Version: 1,
				Endpoints: map[string]model.ProviderModelEndpointSpecification{
					model.ChannelModelEndpointResponses: {
						InputModalities:  []string{"text"},
						OutputModalities: []string{"text"},
					},
				},
			},
		}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadProviderModelSpecificationsFn = originalSpecifications
	})

	{
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Set(ctxkey.AvailableModels, "gpt-5.4")
		c.Params = gin.Params{{Key: "model", Value: "gpt-5.4"}}

		RetrieveModel(c)
		if recorder.Code != 200 {
			t.Fatalf("status code = %d, want 200", recorder.Code)
		}
		item := OpenAIModels{}
		if err := json.Unmarshal(recorder.Body.Bytes(), &item); err != nil {
			t.Fatalf("json.Unmarshal item returned error: %v", err)
		}
		if item.OwnedBy != "openai" {
			t.Fatalf("owned_by = %q, want %q", item.OwnedBy, "openai")
		}
		if len(item.SupportedEndpoints) != 1 || item.SupportedEndpoints[0] != "/v1/responses" {
			t.Fatalf("supported_endpoints = %#v, want [/v1/responses]", item.SupportedEndpoints)
		}
		if len(item.Tags) != 2 || item.Tags[0] != "text" || item.Tags[1] != "reasoning" {
			t.Fatalf("tags = %#v, want [text reasoning]", item.Tags)
		}
		if item.Specification == nil {
			t.Fatal("expected specification in retrieve payload")
		}
	}

	{
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Set(ctxkey.AvailableModels, "gpt-5.4")
		c.Params = gin.Params{{Key: "model", Value: "not-exist"}}

		RetrieveModel(c)
		if recorder.Code != 200 {
			t.Fatalf("status code = %d, want 200", recorder.Code)
		}
		payload := map[string]any{}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("json.Unmarshal error payload returned error: %v", err)
		}
		if _, ok := payload["error"]; !ok {
			t.Fatalf("expected error field in payload, got %v", payload)
		}
	}
}

func TestLoadDashboardProtocolModels_UsesProviderCatalogForDeepSeek(t *testing.T) {
	original := loadProviderProtocolModelsFn
	defer func() {
		loadProviderProtocolModelsFn = original
	}()

	model.DB = nil
	loadProviderProtocolModelsFn = loadDashboardProtocolModels

	got, err := loadDashboardProtocolModels(relaychannel.DeepSeek)
	if err == nil {
		t.Fatalf("expected error when database handle is nil")
	}
	if got != nil {
		t.Fatalf("models = %#v, want nil on db error", got)
	}
}

func TestRetrieveModelFailsWhenProviderMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4")
	c.Params = gin.Params{{Key: "model", Value: "gpt-5.4"}}

	original := loadGroupModelProvidersFn
	originalTags := loadProviderModelTagsFn
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{}, nil
	}
	t.Cleanup(func() {
		loadGroupModelProvidersFn = original
		loadProviderModelTagsFn = originalTags
	})

	RetrieveModel(c)
	if recorder.Code != 400 {
		t.Fatalf("status code = %d, want 400", recorder.Code)
	}
	payload := map[string]any{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}
	if _, ok := payload["error"]; !ok {
		t.Fatalf("expected error field in payload, got %v", payload)
	}
}

func TestBuildUserModelStatusPayloadAggregatesGroupModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(ctxkey.AvailableModels, "gpt-5.4,claude-sonnet-4-6")
	now := healthtrend.BucketStart(helper.GetTimestamp())

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.GroupCatalog{}, &model.GroupModelChannel{}, &model.ChannelTest{}, &model.ChannelProbeObservation{}, &model.ChannelModelAvailability{}); err != nil {
		t.Fatalf("auto migrate model status tables: %v", err)
	}
	if err := db.Create(&model.GroupCatalog{
		Id:      "group-1",
		Name:    "Group 1",
		Enabled: true,
	}).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	if err := db.Create(&[]model.GroupModelChannel{
		{Group: "group-1", Model: "gpt-5.4", ChannelId: "channel-1", Provider: "openai"},
		{Group: "group-1", Model: "gpt-5.4", ChannelId: "channel-2", Provider: "openai"},
		{Group: "group-1", Model: "claude-sonnet-4-6", ChannelId: "channel-3", Provider: "anthropic"},
	}).Error; err != nil {
		t.Fatalf("create group model channels: %v", err)
	}
	if err := db.Create(&[]model.ChannelProbeObservation{
		{ID: "probe-1", ChannelID: "channel-1", BucketStart: now, Source: model.ChannelProbeSourceAutomatic, State: model.ChannelProbeObservationSuccess, Model: "gpt-5.4", Endpoint: model.ChannelModelEndpointChat, StartedAt: now, CompletedAt: now + 1},
		{ID: "probe-2", ChannelID: "channel-2", BucketStart: now, Source: model.ChannelProbeSourceAutomatic, State: model.ChannelProbeObservationFailure, Model: "other-model", Endpoint: model.ChannelModelEndpointResponses, StartedAt: now, CompletedAt: now + 2},
		{ID: "probe-3", ChannelID: "channel-3", BucketStart: now, Source: model.ChannelProbeSourceAutomatic, State: model.ChannelProbeObservationFailure, Model: "different-model", Endpoint: model.ChannelModelEndpointMessages, StartedAt: now, CompletedAt: now + 3},
	}).Error; err != nil {
		t.Fatalf("create channel probe observations: %v", err)
	}
	if err := db.Create(&model.ChannelModelAvailability{
		ChannelID: "channel-3", Model: "claude-sonnet-4-6", UpstreamModel: "claude-sonnet-4-6",
		State: model.ChannelModelAvailabilityMissing, CheckedAt: now, MissingSince: now,
	}).Error; err != nil {
		t.Fatalf("create missing model availability: %v", err)
	}

	originalDB := model.DB
	originalProviders := loadGroupModelProvidersFn
	originalEndpoints := loadGroupModelSupportedEndpointsFn
	originalTags := loadProviderModelTagsFn
	originalChannels := loadSatisfiedChannelsFn
	model.DB = db
	loadGroupModelProvidersFn = func(groupID string, modelNames []string) (map[string]string, error) {
		return map[string]string{
			"gpt-5.4":           "openai",
			"claude-sonnet-4-6": "anthropic",
		}, nil
	}
	loadGroupModelSupportedEndpointsFn = func(groupID string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {model.ChannelModelEndpointResponses, model.ChannelModelEndpointChat},
			"claude-sonnet-4-6": {model.ChannelModelEndpointMessages},
		}, nil
	}
	loadProviderModelTagsFn = func(_ *gorm.DB, providerByModel map[string]string, modelNames []string) (map[string][]string, error) {
		return map[string][]string{
			"gpt-5.4":           {"text"},
			"claude-sonnet-4-6": {"text", "tool_calling"},
		}, nil
	}
	loadSatisfiedChannelsFn = func(groupID string, modelName string) ([]*model.ChannelCandidate, error) {
		switch modelName {
		case "gpt-5.4":
			return []*model.ChannelCandidate{{PlatformChannel: model.PlatformChannel{Id: "channel-1"}}, {PlatformChannel: model.PlatformChannel{Id: "channel-2"}}}, nil
		case "claude-sonnet-4-6":
			return []*model.ChannelCandidate{{PlatformChannel: model.PlatformChannel{Id: "channel-3"}}}, nil
		default:
			return []*model.ChannelCandidate{}, nil
		}
	}
	t.Cleanup(func() {
		model.DB = originalDB
		loadGroupModelProvidersFn = originalProviders
		loadGroupModelSupportedEndpointsFn = originalEndpoints
		loadProviderModelTagsFn = originalTags
		loadSatisfiedChannelsFn = originalChannels
	})

	payload, err := buildUserModelStatusPayload(c)
	if err != nil {
		t.Fatalf("buildUserModelStatusPayload returned error: %v", err)
	}
	if payload.Summary.ModelCount != 2 {
		t.Fatalf("model count = %d, want 2", payload.Summary.ModelCount)
	}
	byModel := map[string]UserModelStatusItem{}
	for _, item := range payload.Models {
		byModel[item.Model] = item
	}
	gpt := byModel["gpt-5.4"]
	if gpt.HealthSource != "probe" {
		t.Fatalf("gpt health source = %q, want probe", gpt.HealthSource)
	}
	if gpt.LastSignalAt != now+2 {
		t.Fatalf("gpt last signal at = %d, want %d", gpt.LastSignalAt, now+2)
	}
	if gpt.Provider != "openai" {
		t.Fatalf("gpt provider = %q, want openai", gpt.Provider)
	}
	if gpt.SupportedCount != 1 || gpt.UnsupportedCount != 1 {
		t.Fatalf("gpt supported/unsupported = %d/%d, want 1/1", gpt.SupportedCount, gpt.UnsupportedCount)
	}
	if gpt.ChannelCount != 2 {
		t.Fatalf("gpt channel count = %d, want 2", gpt.ChannelCount)
	}
	if gpt.AvailabilityStatus != userModelAvailabilityAvailable || gpt.ObservationState != userModelObservationInsufficient {
		t.Fatalf("gpt availability/observation=%s/%s, want available/insufficient", gpt.AvailabilityStatus, gpt.ObservationState)
	}
	if len(gpt.ChannelIDs) != 2 || gpt.ChannelIDs[0] != "channel-1" || gpt.ChannelIDs[1] != "channel-2" {
		t.Fatalf("gpt channel ids = %#v, want [channel-1 channel-2]", gpt.ChannelIDs)
	}
	if len(gpt.HealthPoints) != healthtrend.BucketCount {
		t.Fatalf("gpt health points = %d, want %d", len(gpt.HealthPoints), healthtrend.BucketCount)
	}
	gptObserved := make([]healthtrend.Point, 0)
	for _, point := range gpt.HealthPoints {
		if point.TotalCount > 0 {
			gptObserved = append(gptObserved, point)
		}
	}
	if len(gptObserved) != 1 {
		t.Fatalf("gpt observed points = %d, want 1 from channel health observations", len(gptObserved))
	}
	if gptObserved[0].State != healthtrend.StateWarning || gptObserved[0].SuccessCount != 1 || gptObserved[0].FailureCount != 1 {
		t.Fatalf("gpt channel point = %+v, want warning with 1 healthy and 1 failed channel", gptObserved[0])
	}
	claude := byModel["claude-sonnet-4-6"]
	if claude.HealthSource != "none" {
		t.Fatalf("claude health source = %q, want none for an upstream-missing model", claude.HealthSource)
	}
	if claude.MissingUpstreamChannelCount != 1 {
		t.Fatalf("claude missing upstream channel count = %d, want 1", claude.MissingUpstreamChannelCount)
	}
	if len(claude.HealthPoints) != healthtrend.BucketCount {
		t.Fatalf("claude health points = %d, want %d", len(claude.HealthPoints), healthtrend.BucketCount)
	}
	claudeObserved := make([]healthtrend.Point, 0)
	for _, point := range claude.HealthPoints {
		if point.TotalCount > 0 {
			claudeObserved = append(claudeObserved, point)
		}
	}
	if len(claudeObserved) != 0 {
		t.Fatalf("claude observed points = %+v, want no inherited channel probe for an upstream-missing model", claudeObserved)
	}
	if len(claude.SupportedEndpoints) != 1 || claude.SupportedEndpoints[0] != model.ChannelModelEndpointMessages {
		t.Fatalf("claude endpoints = %#v, want messages", claude.SupportedEndpoints)
	}
	if len(claude.ChannelIDs) != 1 || claude.ChannelIDs[0] != "channel-3" {
		t.Fatalf("claude channel ids = %#v, want [channel-3]", claude.ChannelIDs)
	}
	if err := db.AutoMigrate(&model.ChannelCircuitBreakerState{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ChannelCircuitBreakerState{
		ChannelId: "channel-1", State: model.ChannelCircuitBreakerStateOpen, Reason: "upstream account detail",
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		handler        gin.HandlerFunc
		exposeChannels bool
	}{
		{"personal", GetUserModelStatus, false},
		{"admin", GetAdminModelStatus, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(response)
			ctx.Set("role", 10)
			ctx.Set(ctxkey.AvailableModels, "gpt-5.4,claude-sonnet-4-6")
			tc.handler(ctx)
			var body struct {
				Success bool
				Data    struct{ Models []map[string]json.RawMessage }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || !body.Success || len(body.Data.Models) != 2 {
				t.Fatalf("unexpected status payload: %s", response.Body)
			}
			for _, row := range body.Data.Models {
				if _, ok := row["channel_ids"]; ok != tc.exposeChannels {
					t.Fatalf("unexpected channel IDs in %s view: %s", tc.name, row["channel_ids"])
				}
				if string(row["model"]) == `"gpt-5.4"` {
					_, details := row["runtime_faults"]
					if string(row["runtime_fault_count"]) != "1" || details != tc.exposeChannels {
						t.Fatalf("unexpected fault summary/details in %s view: %s", tc.name, row)
					}
				}
			}
		})
	}
}

func TestLoadUserModelStatusTrafficRowsFiltersClientAbort(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Log{}); err != nil {
		t.Fatalf("auto migrate logs: %v", err)
	}
	now := helper.GetTimestamp()
	rows := []model.Log{
		{Id: "success", Type: model.LogTypeConsume, ChannelId: "channel-1", RequestModelName: "gpt-5.4", CreatedAt: now, ElapsedTime: 1200},
		{Id: "failure", Type: model.LogTypeRelayFailure, ChannelId: "channel-1", RequestModelName: "gpt-5.4", CreatedAt: now, RelayErrorCode: "upstream_unavailable"},
		{Id: "abort", Type: model.LogTypeRelayFailure, ChannelId: "channel-1", RequestModelName: "gpt-5.4", CreatedAt: now, RelayErrorType: "client_abort"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("create logs: %v", err)
	}
	originalLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = originalLogDB })
	got, err := loadUserModelStatusTrafficRows([]string{"channel-1"}, []string{"gpt-5.4"}, now-60)
	if err != nil {
		t.Fatalf("load traffic rows: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("traffic rows=%d, want 1 bucket", len(got))
	}
	if got[0].SuccessCount != 1 || got[0].FailureCount != 1 {
		t.Fatalf("bucket success/failure=%d/%d, want 1/1", got[0].SuccessCount, got[0].FailureCount)
	}
	if got[0].LatencyTotal != 1200 || got[0].LatencyCount != 1 {
		t.Fatalf("bucket latency total/count=%d/%d, want 1200/1", got[0].LatencyTotal, got[0].LatencyCount)
	}
	if got[0].LastObservedAt != now {
		t.Fatalf("bucket last observed at=%d, want %d", got[0].LastObservedAt, now)
	}
}

func TestCalcUserModelStatusTreatsStaleProbeAsUnknown(t *testing.T) {
	item := UserModelStatusItem{
		HealthSource:   "probe",
		LastSignalAt:   helper.GetTimestamp() - userModelStatusFreshnessSeconds - 1,
		ChannelCount:   1,
		SupportedCount: 1,
	}
	calcUserModelStatus(&item)
	if item.HealthLevel != userModelHealthLevelUnknown || item.HealthScore != 0 || item.ObservationState != userModelObservationStale {
		t.Fatalf("stale probe health=%s observation=%s score=%d, want unknown/stale/0", item.HealthLevel, item.ObservationState, item.HealthScore)
	}
}

func TestOpenRouterPricingConvertsPerMillionTokens(t *testing.T) {
	pricing := openRouterPricing(model.ProviderModelDetail{InputPrice: 2.5, OutputPrice: 10, PriceUnit: model.ProviderPriceUnitPer1MTokens})
	if pricing == nil || pricing.Prompt != "2.5e-06" || pricing.Completion != "1e-05" {
		t.Fatalf("pricing = %#v", pricing)
	}
}
