package meta

import (
	"testing"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newEndpointBindingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.ChannelModelEndpoint{}, &model.ChannelModelEndpointPolicy{}); err != nil {
		t.Fatal(err)
	}
	previousDB, previousCache := model.DB, config.MemoryCacheEnabled
	model.DB, config.MemoryCacheEnabled = db, false
	t.Cleanup(func() {
		model.DB, config.MemoryCacheEnabled = previousDB, previousCache
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	return db
}

func TestResolveEndpointBindingResetsPreviousOverrides(t *testing.T) {
	db := newEndpointBindingTestDB(t)
	binding := model.ChannelModelEndpoint{
		ChannelId: "aggregate", Model: "logical", Endpoint: model.ChannelModelEndpointMessages,
		BaseURL: "https://messages.example", Adapter: model.ChannelEndpointAdapterMessages,
		UpstreamPath: "/provider/messages", AuthMode: model.ChannelEndpointAuthModeBearer,
		HeadersJSON: `{"X-Provider":"anthropic"}`, ParametersJSON: `{"region":"east"}`, Enabled: true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	m := &Meta{ChannelId: binding.ChannelId, ChannelProtocol: relaychannel.OpenAI, BaseURL: "https://channel.example"}
	m.ResolveEndpointBinding(binding.Endpoint, binding.Model)
	if m.EndpointAdapter != binding.Adapter || m.BaseURL != binding.BaseURL || m.UpstreamRequestPath != binding.UpstreamPath || m.EndpointUpstreamPath != binding.UpstreamPath {
		t.Fatalf("binding not resolved: %+v", m)
	}
	m.ResolveEndpointBinding(model.ChannelModelEndpointChat, "different-model")
	if m.BaseURL != "https://channel.example" || m.UpstreamRequestPath != model.ChannelModelEndpointChat || m.EndpointAdapter != "" || m.EndpointUpstreamPath != "" || m.EndpointAuthMode != "" || m.EndpointHeadersJSON != "" || m.EndpointParametersJSON != "" {
		t.Fatalf("previous binding leaked: %+v", m)
	}
}

func TestResolveEndpointBindingAccessPolicyTakesPrecedence(t *testing.T) {
	db := newEndpointBindingTestDB(t)
	binding := model.ChannelModelEndpoint{ChannelId: "aggregate", Model: "logical", Endpoint: model.ChannelModelEndpointChat, BaseURL: "https://binding.example"}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	policy := model.ChannelModelEndpointPolicy{
		ID: "access", ChannelId: binding.ChannelId, Model: binding.Model, Endpoint: binding.Endpoint, Enabled: true,
		TemplateKey:   model.ChannelEndpointPolicyTemplateOverrideEndpointBaseURL,
		RequestPolicy: `{"base_url":"https://policy.example"}`,
	}
	if err := db.Create(&policy).Error; err != nil {
		t.Fatal(err)
	}
	m := &Meta{ChannelId: binding.ChannelId, ChannelProtocol: relaychannel.OpenAI, BaseURL: "https://channel.example"}
	m.ResolveEndpointBinding(binding.Endpoint, binding.Model)
	if m.BaseURL != "https://policy.example" || len(m.EndpointPolicies) != 1 || m.EndpointPolicy == nil {
		t.Fatalf("access policy lost precedence: %+v", m)
	}
}

func TestResolveEndpointBindingPrefersLogicalIdentityOverSharedUpstream(t *testing.T) {
	db := newEndpointBindingTestDB(t)
	bindings := []model.ChannelModelEndpoint{
		{ChannelId: "aggregate", Model: "other", Endpoint: model.ChannelModelEndpointChat, BaseURL: "https://other.example"},
		{ChannelId: "aggregate", Model: "requested", Endpoint: model.ChannelModelEndpointChat, BaseURL: "https://requested.example"},
	}
	if err := db.Create(&bindings).Error; err != nil {
		t.Fatal(err)
	}
	m := &Meta{ChannelId: "aggregate", BaseURL: "https://channel.example", ChannelModelConfigs: []model.ChannelModel{
		{Model: "other", UpstreamModel: "requested", Selected: true},
		{Model: "requested", UpstreamModel: "native", Selected: true},
	}}
	m.ResolveEndpointBinding(model.ChannelModelEndpointChat, "requested", "native")
	if m.BaseURL != "https://requested.example" {
		t.Fatalf("selected another model's binding: %s", m.BaseURL)
	}
}
