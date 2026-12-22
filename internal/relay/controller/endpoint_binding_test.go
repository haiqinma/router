package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/client"
	"github.com/yeying-community/router/common/config"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newRelayEndpointBindingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&adminmodel.ChannelModelEndpoint{}, &adminmodel.ChannelModelEndpointPolicy{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldCache := adminmodel.DB, config.MemoryCacheEnabled
	adminmodel.DB, config.MemoryCacheEnabled = db, false
	t.Cleanup(func() {
		adminmodel.DB, config.MemoryCacheEnabled = oldDB, oldCache
		sqlDB, _ := db.DB()
		_ = sqlDB.Close()
	})
	return db
}

// Exercise persisted bindings, relay eligibility, request assembly, HTTP
// authentication and response parsing together against a deterministic upstream.
func TestAggregateEndpointBindingRequestAndResponse(t *testing.T) {
	client.Init()
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ name, endpoint, adapter, modelType, body, response string }{
		{"messages", adminmodel.ChannelModelEndpointMessages, adminmodel.ChannelEndpointAdapterMessages, adminmodel.ProviderModelTypeText,
			`{"model":"logical","messages":[{"role":"user","content":"hello"}],"max_tokens":16}`,
			`{"id":"msg_1","type":"message","role":"assistant","model":"native","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`},
		{"embeddings", adminmodel.ChannelModelEndpointEmbeddings, adminmodel.ChannelEndpointAdapterEmbeddings, adminmodel.ProviderModelTypeEmbedding,
			`{"model":"logical","input":"hello"}`,
			`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1,0.2]}],"model":"native","usage":{"prompt_tokens":2,"total_tokens":2}}`},
		{"responses", adminmodel.ChannelModelEndpointResponses, adminmodel.ChannelEndpointAdapterResponses, adminmodel.ProviderModelTypeText,
			`{"model":"logical","input":"hello","max_output_tokens":16}`,
			`{"id":"resp_1","object":"response","status":"completed","model":"native","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`},
		{"chat", adminmodel.ChannelModelEndpointChat, adminmodel.ChannelEndpointAdapterChatCompletions, adminmodel.ProviderModelTypeText,
			`{"model":"logical","messages":[{"role":"user","content":"hello"}]}`,
			`{"id":"chat_1","object":"chat.completion","model":"native","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`},
		{"native-minimax", adminmodel.ChannelModelEndpointMessages, "minimax", adminmodel.ProviderModelTypeText,
			`{"model":"logical","messages":[{"role":"user","content":"hello"}],"max_tokens":16}`,
			`{"id":"msg_1","type":"message","role":"assistant","model":"native","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`},
		{"native-anthropic", adminmodel.ChannelModelEndpointMessages, "anthropic", adminmodel.ProviderModelTypeText,
			`{"model":"logical","messages":[{"role":"user","content":"hello"}],"max_tokens":16}`,
			`{"id":"msg_1","type":"message","role":"assistant","model":"native","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`},
		{"native-openai", adminmodel.ChannelModelEndpointChat, "openai", adminmodel.ProviderModelTypeText,
			`{"model":"logical","messages":[{"role":"user","content":"hello"}]}`,
			`{"id":"chat_1","object":"chat.completion","model":"native","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newRelayEndpointBindingTestDB(t)
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/custom/"+tc.name || r.Header.Get("X-Api-Key") != "channel-secret" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Provider") != "aggregate" {
					t.Errorf("wrong upstream destination or headers: %s %v", r.URL.Path, r.Header)
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if payload["model"] != "native" || payload["region"] != "east" {
					t.Errorf("binding or mapping missing from upstream body: %v", payload)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.response)
			}))
			defer server.Close()
			binding := adminmodel.ChannelModelEndpoint{ChannelId: "aggregate", Model: "logical", Endpoint: tc.endpoint, Enabled: true,
				Adapter: tc.adapter, BaseURL: server.URL, UpstreamPath: "/custom/" + tc.name, AuthMode: adminmodel.ChannelEndpointAuthModeXAPIKey,
				HeadersJSON: `{"X-Provider":"aggregate"}`, ParametersJSON: `{"region":"east"}`,
			}
			if err := db.Create(&binding).Error; err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, tc.endpoint, strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			m := &meta.Meta{ChannelId: "aggregate", ChannelProtocol: relaychannel.OpenAI, BaseURL: "https://unused.example", APIKey: "channel-secret",
				Mode: relaymode.GetByPath(tc.endpoint), RequestURLPath: tc.endpoint, OriginModelName: "logical", ActualModelName: "native",
				ChannelModelConfigs: []adminmodel.ChannelModel{{Model: "logical", UpstreamModel: "native", Selected: true, Type: tc.modelType}},
			}
			m.ResolveEndpointBinding(tc.endpoint, "logical", "native")
			mode, _, err := resolveChannelTextUpstream(m, "logical", "native")
			if err != nil {
				t.Fatal(err)
			}
			m.UpstreamMode = mode
			a := relay.GetAdaptorForMeta(m)
			if a == nil {
				t.Fatal("binding adapter missing")
			}
			a.Init(m)
			request := &relaymodel.GeneralOpenAIRequest{}
			if err := json.Unmarshal([]byte(tc.body), request); err != nil {
				t.Fatal(err)
			}
			request.Model = "native"
			body, err := getRequestBody(c, m, request, a, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := a.DoRequest(c, m, body)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			usage, relayErr := a.DoResponse(c, resp, m)
			if relayErr != nil {
				t.Fatalf("response failed: %+v", relayErr)
			}
			if usage == nil || usage.PromptTokens != 2 || recorder.Code != http.StatusOK || recorder.Body.Len() == 0 || calls != 1 {
				t.Fatalf("wrong response/usage: calls=%d usage=%+v response=%s", calls, usage, recorder.Body.String())
			}
			if err := db.Model(&binding).Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
			if _, _, err := resolveChannelTextUpstream(m, "logical", "native"); err == nil {
				t.Fatal("disabled endpoint remained routable")
			}
		})
	}
}
