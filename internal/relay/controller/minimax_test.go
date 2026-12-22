package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common/config"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/adaptor/minimax"
	"github.com/yeying-community/router/internal/relay/apitype"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestMiniMaxRawTextBodyPreservesEndpointFieldsWithModelMapping(t *testing.T) {
	previousEnforce := config.EnforceIncludeUsage
	t.Cleanup(func() { config.EnforceIncludeUsage = previousEnforce })
	for _, enforce := range []bool{false, true} {
		old := config.EnforceIncludeUsage
		config.EnforceIncludeUsage = enforce
		for _, tt := range []struct {
			mode int
			path string
		}{
			{relaymode.ChatCompletions, "/v1/chat/completions"},
			{relaymode.Messages, "/v1/messages"},
			{relaymode.Responses, "/v1/responses"},
		} {
			raw := []byte(`{"model":"alias","stream":true,"messages":[{"role":"user","content":"hello"}],"input":"hello","thinking":{"type":"adaptive"},"output_config":{"effort":"max"},"reasoning":{"effort":"high"},"large_integer":9007199254740993,"video_extension":{"url":"https://example.com/video.mp4"}}`)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(string(raw)))
			m := &meta.Meta{EndpointAdapter: "minimax", APIType: apitype.MiniMax, ChannelProtocol: relaychannel.Minimax, Mode: tt.mode, UpstreamMode: tt.mode, OriginModelName: "alias", ActualModelName: "MiniMax-M4"}
			billingBody, err := prepareTextBillingRequestBody(c, m, raw)
			if err != nil {
				t.Fatal(err)
			}
			reader, err := getRequestBody(c, m, &relaymodel.GeneralOpenAIRequest{Model: "MiniMax-M4"}, &minimax.Adaptor{}, billingBody)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			var before, after map[string]json.RawMessage
			_ = json.Unmarshal(raw, &before)
			_ = json.Unmarshal(got, &after)
			if string(after["model"]) != `"MiniMax-M4"` {
				t.Fatalf("mode %d model not mapped", tt.mode)
			}
			for key, value := range before {
				if key != "model" && string(value) != string(after[key]) {
					t.Fatalf("mode=%d enforce_usage=%t field=%s lost: %s", tt.mode, enforce, key, got)
				}
			}
		}
		config.EnforceIncludeUsage = old
	}
}

func TestMiniMaxPersonalAndPublishedOfferTextEndpoints(t *testing.T) {
	for _, offer := range []bool{false, true} {
		for _, tt := range []struct {
			mode int
			path string
		}{
			{relaymode.ChatCompletions, adminmodel.ChannelModelEndpointChat},
			{relaymode.Messages, adminmodel.ChannelModelEndpointMessages},
			{relaymode.Responses, adminmodel.ChannelModelEndpointResponses},
		} {
			if offer && tt.mode == relaymode.Messages {
				continue
			}
			m := &meta.Meta{EndpointAdapter: "minimax", APIType: apitype.MiniMax, ChannelProtocol: relaychannel.Minimax, Mode: tt.mode, RequestURLPath: tt.path, ChannelModelConfigs: []adminmodel.ChannelModel{{Model: "MiniMax-M4", Type: adminmodel.ProviderModelTypeText, Selected: true, Endpoint: tt.path}}}
			if offer {
				m.CommunityOfferID = "offer"
			} else {
				m.PersonalChannelID = "personal"
			}
			mode, path, err := resolveChannelTextUpstream(m, "MiniMax-M4", "MiniMax-M4")
			if err != nil || mode != tt.mode || path != tt.path {
				t.Fatalf("offer=%t mode=%d path=%s err=%v", offer, mode, path, err)
			}
		}
	}
}

func TestMiniMaxDoesNotConvertBetweenTextEndpoints(t *testing.T) {
	for _, from := range []int{relaymode.ChatCompletions, relaymode.Messages, relaymode.Responses} {
		for _, to := range []int{relaymode.ChatCompletions, relaymode.Messages, relaymode.Responses} {
			_, err := convertTextRequestForUpstream(&relaymodel.GeneralOpenAIRequest{Model: "MiniMax-M4"}, from, to)
			if (from != to) != (err != nil) {
				t.Fatalf("endpoint conversion %d -> %d err=%v", from, to, err)
			}
		}
	}
}
