package deepl

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/outputlimit"
)

func TestConvertedDeepLStreamUsesSharedOutputLimiter(t *testing.T) {
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	previousClient := common.RDB
	common.RDB = client
	t.Cleanup(func() { common.RDB = previousClient; _ = client.Close() })
	text := strings.Repeat("translated text stays complete ", 24)
	budget := openai.CountTokenText(text, "gpt-4o") - 1
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Set(outputlimit.ContextKey, outputlimit.New("deepl-user", "deepl-token", 0, int64(budget), "gpt-4o"))
		encoded, _ := json.Marshal(Response{Translations: []Translation{{Text: text}}})
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(encoded)))}
		if relayErr := StreamHandler(c, resp, "gpt-4o"); relayErr != nil {
			t.Errorf("converted stream failed: %+v", relayErr)
		}
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	resp, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	encoded, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var joined strings.Builder
	chunks, finished, roles := 0, 0, 0
	for _, block := range strings.Split(strings.TrimSpace(string(encoded)), "\n\n") {
		data := strings.TrimPrefix(block, "data: ")
		if data == "[DONE]" {
			continue
		}
		var payload openai.ChatCompletionsStreamResponse
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			t.Fatal(err)
		}
		for _, choice := range payload.Choices {
			joined.WriteString(choice.Delta.StringContent())
			if choice.Delta.Role != "" {
				roles++
			}
			if choice.FinishReason != nil {
				finished++
			}
		}
		chunks++
	}
	if chunks < 2 || joined.String() != text || finished != 1 || roles != 1 {
		t.Fatalf("converted stream bypassed splitting or changed metadata: chunks=%d text-preserved=%t finish=%d roles=%d", chunks, joined.String() == text, finished, roles)
	}
}
