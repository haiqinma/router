package channel

import (
	"testing"

	"github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newChannelHealthProbeTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&model.ChannelModel{}, &model.ChannelModelEndpoint{}, &model.ProviderModel{}, &model.ChannelTest{}, &model.Log{},
		&model.GroupCatalog{}, &model.GroupModel{}, &model.GroupChannel{}, &model.GroupModelChannel{},
	); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func TestListEnabledGroupHealthProbeModelsUsesActiveServiceEdges(t *testing.T) {
	db := newChannelHealthProbeTestDB(t)
	groups := []model.GroupCatalog{
		{Id: "group-active", Name: "active", Enabled: true},
		{Id: "group-disabled", Name: "disabled", Enabled: false},
	}
	if err := db.Create(&groups).Error; err != nil {
		t.Fatalf("create groups: %v", err)
	}
	groupModels := []model.GroupModel{
		{Group: "group-active", Model: "gpt-5.5", Enabled: true},
		{Group: "group-disabled", Model: "claude-sonnet-4-6", Enabled: true},
	}
	if err := db.Create(&groupModels).Error; err != nil {
		t.Fatalf("create group models: %v", err)
	}
	groupChannels := []model.GroupChannel{
		{Group: "group-active", ChannelId: "channel-active", Enabled: true},
		{Group: "group-active", ChannelId: "channel-binding-disabled", Enabled: false},
		{Group: "group-disabled", ChannelId: "channel-disabled-group", Enabled: true},
	}
	if err := db.Create(&groupChannels).Error; err != nil {
		t.Fatalf("create group channels: %v", err)
	}
	bindings := []model.GroupModelChannel{
		{Group: "group-active", Model: "gpt-5.5", ChannelId: "channel-active"},
		{Group: "group-active", Model: "gpt-5.5", ChannelId: "channel-binding-disabled"},
		{Group: "group-disabled", Model: "claude-sonnet-4-6", ChannelId: "channel-disabled-group"},
		{Group: "group-active", Model: "unconfigured-model", ChannelId: "channel-active"},
	}
	if err := db.Create(&bindings).Error; err != nil {
		t.Fatalf("create group-model-channel bindings: %v", err)
	}
	channelModels := []model.ChannelModel{
		{ChannelId: "channel-active", Model: "gpt-5.5", Selected: true, PublishEnabled: true},
		{ChannelId: "channel-binding-disabled", Model: "gpt-5.5", Selected: true, PublishEnabled: true},
		{ChannelId: "channel-disabled-group", Model: "claude-sonnet-4-6", Selected: true, PublishEnabled: true},
		{ChannelId: "channel-active", Model: "unconfigured-model", Selected: true, PublishEnabled: true},
		{ChannelId: "channel-active", Model: "runtime-disabled-model", Selected: true, PublishEnabled: true, DisabledAt: 100, DisabledReason: "temporarily disabled"},
		{ChannelId: "channel-active", Model: "unpublished-model", Selected: true, PublishEnabled: false},
	}
	if err := db.Create(&channelModels).Error; err != nil {
		t.Fatalf("create channel models: %v", err)
	}

	rows, err := listEnabledGroupHealthProbeModels(db)
	if err != nil {
		t.Fatalf("list eligible probe models: %v", err)
	}
	if len(rows) != 1 || rows[0].ChannelId != "channel-active" || rows[0].Model != "gpt-5.5" {
		t.Fatalf("eligible models = %#v, want only active group supply edge", rows)
	}
}

func TestPersonalHealthProbeKeepsConfiguredModelType(t *testing.T) {
	rows := buildPersonalChannelHealthProbeModels(model.PersonalChannel{
		Id: "personal-1", Protocol: "openai", Models: []string{"gpt-image-1"},
	})
	if len(rows) != 1 || rows[0].Type != model.ProviderModelTypeImage || rows[0].ChannelId != "personal:personal-1" {
		t.Fatalf("personal image probe models = %#v, want image type and personal candidate id", rows)
	}
}

func addHealthProbeEndpointFixture(t *testing.T, db *gorm.DB, channelID string, modelID string, provider string, endpoint string) {
	t.Helper()
	if err := db.Create(&model.ProviderModel{
		Provider:           provider,
		Model:              modelID,
		Tags:               model.ProviderModelTagText,
		SupportedEndpoints: endpoint,
	}).Error; err != nil {
		t.Fatalf("create provider model: %v", err)
	}
	if err := db.Create(&model.ChannelModelEndpoint{
		ChannelId: channelID,
		Model:     modelID,
		Endpoint:  endpoint,
		Enabled:   true,
	}).Error; err != nil {
		t.Fatalf("create channel model endpoint: %v", err)
	}
}

func TestSelectChannelHealthProbeEndpointUsesEnabledOfficialEndpoint(t *testing.T) {
	db := newChannelHealthProbeTestDB(t)
	row := model.ChannelModel{
		ChannelId:     "qwen-channel",
		Model:         "qwen3.8-omni-flash",
		UpstreamModel: "qwen3.8-omni-flash",
		Provider:      "qwen",
		Type:          model.ProviderModelTypeText,
		Endpoint:      model.ChannelModelEndpointResponses,
	}
	if err := db.Create(&model.ProviderModel{
		Provider:           "qwen",
		Model:              row.Model,
		Tags:               model.ProviderModelTagText,
		SupportedEndpoints: model.ChannelModelEndpointChat,
	}).Error; err != nil {
		t.Fatalf("create provider model: %v", err)
	}
	if err := db.Create(&model.ChannelModelEndpoint{
		ChannelId: "qwen-channel",
		Model:     row.Model,
		Endpoint:  model.ChannelModelEndpointChat,
		Enabled:   true,
	}).Error; err != nil {
		t.Fatalf("create enabled endpoint: %v", err)
	}

	endpoint, err := selectChannelHealthProbeEndpoint(db, row)
	if err != nil {
		t.Fatalf("select endpoint: %v", err)
	}
	if endpoint != model.ChannelModelEndpointChat {
		t.Fatalf("endpoint=%q, want %q", endpoint, model.ChannelModelEndpointChat)
	}
}

func TestSelectChannelHealthProbeEndpointRequiresOfficialIntersection(t *testing.T) {
	db := newChannelHealthProbeTestDB(t)
	row := model.ChannelModel{
		ChannelId:     "qwen-channel",
		Model:         "qwen3.8-omni-flash",
		UpstreamModel: "qwen3.8-omni-flash",
		Provider:      "qwen",
		Type:          model.ProviderModelTypeText,
		Endpoint:      model.ChannelModelEndpointResponses,
	}
	if err := db.Create(&model.ProviderModel{
		Provider:           "qwen",
		Model:              row.Model,
		Tags:               model.ProviderModelTagText,
		SupportedEndpoints: model.ChannelModelEndpointChat,
	}).Error; err != nil {
		t.Fatalf("create provider model: %v", err)
	}
	if err := db.Create(&model.ChannelModelEndpoint{
		ChannelId: "qwen-channel",
		Model:     row.Model,
		Endpoint:  model.ChannelModelEndpointResponses,
		Enabled:   true,
	}).Error; err != nil {
		t.Fatalf("create enabled endpoint: %v", err)
	}

	endpoint, err := selectChannelHealthProbeEndpoint(db, row)
	if err != nil {
		t.Fatalf("select endpoint: %v", err)
	}
	if endpoint != "" {
		t.Fatalf("endpoint=%q, want empty for no official intersection", endpoint)
	}
}

func TestPersistAutomaticProbeDoesNotUpdateEndpointConfiguration(t *testing.T) {
	db := newChannelHealthProbeTestDB(t)
	if err := db.AutoMigrate(&model.PlatformChannel{}, &model.ChannelModelPriceComponent{}, &model.ChannelModelEndpointTestResult{}); err != nil {
		t.Fatalf("migrate endpoint test results: %v", err)
	}
	if err := db.Create(&model.PlatformChannel{Id: "image-channel", Name: "image-channel"}).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	result := model.ChannelTest{
		ChannelId: "image-channel",
		Model:     "gpt-5.5",
		Endpoint:  model.ChannelModelEndpointResponses,
		Source:    "automatic_probe",
		Status:    model.ChannelTestStatusUnsupported,
		Supported: false,
		TestedAt:  1_800_000_000,
		Message:   "upstream model unavailable",
	}
	if err := persistChannelModelTests("image-channel", "probe-task", []model.ChannelTest{result}); err != nil {
		t.Fatalf("persist automatic probe: %v", err)
	}
	var endpointResult model.ChannelModelEndpointTestResult
	if err := db.First(&endpointResult).Error; err == nil {
		t.Fatal("automatic probe must not create endpoint configuration test result")
	}
	var signal model.ChannelTest
	if err := db.First(&signal, "channel_id = ? AND model = ?", "image-channel", "gpt-5.5").Error; err != nil {
		t.Fatalf("load health signal: %v", err)
	}
	if signal.Source != "automatic_probe" {
		t.Fatalf("signal source=%q, want automatic_probe", signal.Source)
	}
}
