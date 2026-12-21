package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/internal/admin/model"
	_ "github.com/yeying-community/router/internal/admin/repository/group"
	"github.com/yeying-community/router/internal/relay/responsestate"
	"github.com/yeying-community/router/internal/testutil"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newPersonalProviderRoutingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.PersonalChannel{}, &model.PersonalDefaultGroup{}, &model.PersonalChannelModelRoute{}, &model.CommunityOfferModelRoute{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := model.DB
	previousSecret := config.JWTSecret
	previousFallbacks := config.JWTFallbackSecrets
	model.DB = db
	config.JWTSecret = "personal-provider-routing-test-secret"
	config.JWTFallbackSecrets = nil
	t.Cleanup(func() {
		model.DB = previousDB
		config.JWTSecret = previousSecret
		config.JWTFallbackSecrets = previousFallbacks
	})
	if err := model.SetPersonalDefaultGroupEnabled("user-a", true); err != nil {
		t.Fatal(err)
	}
	return db
}

func newPersonalProviderRelayContext(t *testing.T, modelName string, policy string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/public/chat/completions", bytes.NewBufferString(`{"model":"`+modelName+`","messages":[{"role":"user","content":"hello"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(ctxkey.Id, "user-a")
	c.Set(ctxkey.RequestModel, modelName)
	c.Set(ctxkey.PersonalRoutePolicy, policy)
	c.Set(ctxkey.TokenRemainQuota, int64(0))
	c.Set(ctxkey.TokenUnlimitedQuota, false)
	return c, recorder
}

func TestDistributePersonalOnlyUsesPrivateConnectionWithoutCommunityEntitlement(t *testing.T) {
	newPersonalProviderRoutingTestDB(t)
	connection := &model.PersonalChannel{
		UserId: "user-a", Name: "private OpenAI", Protocol: "openai", BaseURL: "",
		Models: []string{"private-model"}, Priority: 20,
	}
	if err := model.CreatePersonalChannel(connection, "sk-personal"); err != nil {
		t.Fatalf("create private connection: %v", err)
	}
	c, recorder := newPersonalProviderRelayContext(t, "private-model", model.PersonalRoutePolicyPersonalOnly)

	Distribute()(c)

	if recorder.Code >= http.StatusBadRequest {
		t.Fatalf("distribute status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := c.GetString(ctxkey.ChannelId); got != model.PersonalChannelIDPrefix+connection.Id {
		t.Fatalf("channel ID = %q, want personal connection", got)
	}
	if got := c.GetString(ctxkey.Group); got != "" {
		t.Fatalf("personal-only request unexpectedly resolved community group %q", got)
	}
	if got := c.GetString(ctxkey.PersonalChannelID); got != connection.Id {
		t.Fatalf("personal provider ID = %q, want %q", got, connection.Id)
	}
}

func TestTokenMonetaryQuotaExhaustedUsesTokenAuthSnapshot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	if tokenMonetaryQuotaExhausted(c) {
		t.Fatal("missing token snapshot must not block request")
	}
	c.Set(ctxkey.TokenRemainQuota, int64(0))
	c.Set(ctxkey.TokenUnlimitedQuota, false)
	if !tokenMonetaryQuotaExhausted(c) {
		t.Fatal("zero finite monetary quota must block a community selection")
	}
	c.Set(ctxkey.TokenUnlimitedQuota, true)
	if tokenMonetaryQuotaExhausted(c) {
		t.Fatal("unlimited monetary quota must not block request")
	}
}

func TestDistributeResponsesKeepsPinnedPersonalConnectionAcrossPolicies(t *testing.T) {
	newPersonalProviderRoutingTestDB(t)
	testutil.UseRedis(t)
	pinned := &model.PersonalChannel{
		UserId: "user-a", Name: "pinned connection", Protocol: "openai", BaseURL: "",
		Models: []string{"private-model"}, Priority: 1,
	}
	preferred := &model.PersonalChannel{
		UserId: "user-a", Name: "new preferred connection", Protocol: "openai", BaseURL: "",
		Models: []string{"private-model"}, Priority: 100,
	}
	if err := model.CreatePersonalChannel(pinned, "sk-pinned"); err != nil {
		t.Fatalf("create pinned connection: %v", err)
	}
	if err := model.CreatePersonalChannel(preferred, "sk-preferred"); err != nil {
		t.Fatalf("create preferred connection: %v", err)
	}
	responsestate.StoreRoute("resp_pinned", model.PersonalChannelIDPrefix+pinned.Id)
	c, recorder := newPersonalProviderRelayContext(t, "private-model", model.PersonalRoutePolicyPersonalFirst)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/public/responses", bytes.NewBufferString(`{"model":"private-model","previous_response_id":"resp_pinned"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(ctxkey.ResponsesPreviousResponseID, "resp_pinned")

	Distribute()(c)

	if recorder.Code >= http.StatusBadRequest {
		t.Fatalf("distribute status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := c.GetString(ctxkey.ChannelId); got != model.PersonalChannelIDPrefix+pinned.Id {
		t.Fatalf("channel ID = %q, want pinned %q", got, pinned.Id)
	}
}

func TestDistributeResponsesRejectsDeletedPinnedPersonalConnection(t *testing.T) {
	db := newPersonalProviderRoutingTestDB(t)
	testutil.UseRedis(t)
	connection := &model.PersonalChannel{
		UserId: "user-a", Name: "deleted connection", Protocol: "openai", BaseURL: "",
		Models: []string{"private-model"}, Priority: 1,
	}
	if err := model.CreatePersonalChannel(connection, "sk-deleted"); err != nil {
		t.Fatalf("create connection: %v", err)
	}
	responsestate.StoreRoute("resp_deleted", model.PersonalChannelIDPrefix+connection.Id)
	if err := db.Delete(&model.PersonalChannel{}, "id = ?", connection.Id).Error; err != nil {
		t.Fatalf("delete connection: %v", err)
	}
	c, recorder := newPersonalProviderRelayContext(t, "private-model", model.PersonalRoutePolicyPersonalFirst)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/public/responses", bytes.NewBufferString(`{"model":"private-model","previous_response_id":"resp_deleted"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(ctxkey.ResponsesPreviousResponseID, "resp_deleted")

	Distribute()(c)

	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusConflict, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "已绑定的 Responses 会话上游不可用") {
		t.Fatalf("response = %s", recorder.Body.String())
	}
}

func TestDistributePersonalOnlyRejectsMissingConnectionBeforeCommunityLookup(t *testing.T) {
	newPersonalProviderRoutingTestDB(t)
	c, recorder := newPersonalProviderRelayContext(t, "private-model", model.PersonalRoutePolicyPersonalOnly)

	Distribute()(c)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusServiceUnavailable, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "没有可用的个人供应商连接") {
		t.Fatalf("missing connection response = %s", recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "no such table") {
		t.Fatalf("personal-only request attempted community entitlement lookup: %s", recorder.Body.String())
	}
}

// resetConflictingResponsesState underpins the regular-community-channel pin
// failover (task 149): when a pinned channel is unavailable, the distributor
// resets the Responses state and falls through to normal selection instead of
// returning 409. This verifies the reset strips the now-invalid identifiers and
// clears the stateful context so downstream selection is not re-pinned.
func TestResetConflictingResponsesStateStripsPinnedIdentifiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	body := `{"model":"m","previous_response_id":"resp_old","input":[{"type":"message","id":"msg_old","role":"user","content":"hi"}]}`
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/public/responses", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(ctxkey.ResponsesPreviousResponseID, "resp_old")
	c.Set(ctxkey.ResponsesItemIDs, []string{"msg_old"})
	c.Set(ctxkey.ResponsesStatefulRequest, true)

	if err := resetConflictingResponsesState(c); err != nil {
		t.Fatalf("reset error: %v", err)
	}

	if got := c.GetString(ctxkey.ResponsesPreviousResponseID); got != "" {
		t.Fatalf("previous_response_id context = %q, want cleared", got)
	}
	if c.GetBool(ctxkey.ResponsesStatefulRequest) {
		t.Fatal("stateful flag must be cleared after reset")
	}
	raw, _ := common.GetRequestBody(c)
	if strings.Contains(string(raw), "resp_old") {
		t.Fatalf("rewritten body still carries previous_response_id: %s", string(raw))
	}
	if strings.Contains(string(raw), "msg_old") {
		t.Fatalf("rewritten body still carries stale item id: %s", string(raw))
	}
	if !strings.Contains(string(raw), "\"content\":\"hi\"") {
		t.Fatalf("rewritten body dropped replayable content: %s", string(raw))
	}
}

func TestOrderedPersonalGroupUsesLiveOwnerAndTokenSelection(t *testing.T) {
	db := newPersonalProviderRoutingTestDB(t)
	if err := db.AutoMigrate(&model.UserPackageSubscription{}, &model.GroupCatalog{}, &model.UserBalanceLot{}, &model.Redemption{}, &model.TopupOrder{}, &model.GroupModel{}); err != nil {
		t.Fatal(err)
	}
	connection := &model.PersonalChannel{UserId: "user-a", Name: "self", Protocol: "openai", Models: []string{"private-model"}}
	if err := model.CreatePersonalChannel(connection, "test-key"); err != nil {
		t.Fatal(err)
	}
	check := func(owner string, order []string, selected bool) {
		t.Helper()
		c, response := newPersonalProviderRelayContext(t, "private-model", model.RoutePolicyGroupOrder)
		c.Set(ctxkey.Id, owner)
		c.Request.URL.Path = model.ChannelModelEndpointResponses
		c.Set(ctxkey.TokenGroupOrder, order)
		Distribute()(c)
		if selected {
			if response.Code != 200 || c.GetString(ctxkey.Group) != model.PersonalDefaultGroupID || c.GetString(ctxkey.PersonalChannelID) != connection.Id || c.GetString(ctxkey.EntitlementSourceType) != model.PersonalChannelSourceType {
				t.Fatalf("expected owner personal channel, got status=%d group=%q channel=%q body=%s", response.Code, c.GetString(ctxkey.Group), c.GetString(ctxkey.ChannelId), response.Body.String())
			}
		} else if response.Code < 400 || c.GetString(ctxkey.ChannelId) != "" || strings.Contains(response.Body.String(), "no such table") {
			t.Fatalf("unexpected denied route: %d %s", response.Code, response.Body.String())
		}
	}
	order := []string{"group-a", model.PersonalDefaultGroupID, "group-b"}
	check("user-a", order, true)
	chat, _ := newPersonalProviderRelayContext(t, "private-model", model.RoutePolicyGroupOrder)
	chat.Set(ctxkey.TokenGroupOrder, order)
	Distribute()(chat)
	if chat.GetString(ctxkey.ChannelId) != "" {
		t.Fatal("Responses-only personal channel selected for chat completions")
	}
	check("user-a", nil, false)
	if err := model.SetPersonalDefaultGroupEnabled("user-b", true); err != nil {
		t.Fatal(err)
	}
	check("user-b", order, false)
	if err := model.SetPersonalDefaultGroupEnabled("user-a", false); err != nil {
		t.Fatal(err)
	}
	check("user-a", order, false)
	if err := model.SetPersonalDefaultGroupEnabled("user-a", true); err != nil {
		t.Fatal(err)
	}
	check("user-a", order, true)
}

func TestMixedGroupFallbackUsesServingOwnerAndEntitlement(t *testing.T) {
	db := newPersonalProviderRoutingTestDB(t)
	if err := db.AutoMigrate(&model.UserPackageSubscription{}, &model.GroupCatalog{}, &model.UserBalanceLot{}, &model.Redemption{}, &model.TopupOrder{}, &model.GroupModel{}, &model.GroupModelChannel{}, &model.PlatformChannel{}, &model.ChannelModel{}, &model.ChannelModelEndpoint{}, &model.ChannelModelEndpointTestResult{}, &model.ChannelModelPriceComponent{}); err != nil {
		t.Fatal(err)
	}
	const name = "gpt-4o"
	for _, id := range []string{"a", "b"} {
		for _, row := range []any{
			&model.GroupCatalog{Id: id, Name: id, Enabled: true},
			&model.UserPackageSubscription{Id: "sub-" + id, UserID: "user-a", GroupID: id, PackageID: "package-" + id},
			&model.GroupModel{Group: id, Model: name, Enabled: true, Provider: "openai"},
			&model.GroupModelChannel{Group: id, Model: name, ChannelId: "platform-" + id, UpstreamModel: name},
			&model.PlatformChannel{Id: "platform-" + id, Name: id, Status: model.ChannelStatusEnabled, Protocol: "openai"},
			&model.ChannelModel{ChannelId: "platform-" + id, Model: name, Endpoint: model.ChannelModelEndpointResponses, Selected: true, PublishEnabled: true},
			&model.ChannelModelEndpoint{ChannelId: "platform-" + id, Model: name, Endpoint: model.ChannelModelEndpointResponses, Enabled: true},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	private := &model.PersonalChannel{UserId: "user-a", Name: "mine", Protocol: "openai", Models: []string{name}}
	if err := model.CreatePersonalChannel(private, "private-test-key"); err != nil {
		t.Fatal(err)
	}
	c, response := newPersonalProviderRelayContext(t, name, model.RoutePolicyGroupOrder)
	c.Set(ctxkey.TokenUnlimitedQuota, true)
	c.Request.URL.Path = model.ChannelModelEndpointResponses
	c.Set(ctxkey.TokenGroupOrder, []string{"a", model.PersonalDefaultGroupID, "b"})
	Distribute()(c)
	if response.Code != 200 || c.GetString(ctxkey.Group) != "a" {
		t.Fatalf("initial selection %s %s", c.GetString(ctxkey.Group), response.Body.String())
	}
	for _, want := range []struct{ groupID, channelID, sourceID string }{
		{model.PersonalDefaultGroupID, model.PersonalChannelIDPrefix + private.Id, "user-a"}, {"b", "platform-b", "sub-b"},
	} {
		next, err := NextEntitlementGroupChannel(c, name, func(*model.ChannelCandidate) bool { return true })
		if err != nil || next == nil || next.Id != want.channelID || c.GetString(ctxkey.Group) != want.groupID || c.GetString(ctxkey.EntitlementSourceId) != want.sourceID {
			t.Fatalf("next channel=%v group=%s source=%s err=%v", next != nil, c.GetString(ctxkey.Group), c.GetString(ctxkey.EntitlementSourceId), err)
		}
	}
}

func TestMiniMaxPersonalChannelRoutesEveryDeclaredTextEndpoint(t *testing.T) {
	newPersonalProviderRoutingTestDB(t)
	connection := &model.PersonalChannel{UserId: "user-a", Name: "MiniMax personal", Protocol: "minimax", Models: []string{"MiniMax-M4"}}
	if err := model.CreatePersonalChannel(connection, "minimax-test-key"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
		c, recorder := newPersonalProviderRelayContext(t, "MiniMax-M4", model.RoutePolicyGroupOrder)
		c.Request.URL.Path = path
		c.Set(ctxkey.TokenGroupOrder, []string{model.PersonalDefaultGroupID})
		channel, _, err := listRouteCandidates(c, model.PersonalDefaultGroupID, "MiniMax-M4")
		if err != nil || len(channel) != 1 {
			t.Fatalf("path=%s candidates=%d error=%v body=%s", path, len(channel), err, recorder.Body.String())
		}
		if !personalCandidateSupportsRequest(channel[0], "MiniMax-M4", path) {
			t.Fatalf("MiniMax endpoint %s rejected", path)
		}
		if personalCandidateSupportsRequest(channel[0], "MiniMax-M4", "/v1/embeddings") {
			t.Fatal("MiniMax embeddings incorrectly allowed")
		}
	}
}
