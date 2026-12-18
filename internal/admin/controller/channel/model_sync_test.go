package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestInferUpstreamModelCardTypePrioritizesOutputModalities(t *testing.T) {
	tests := []struct{ name, card, want string }{
		{"DeepSeek Flash", `{"id":"deepseek-flash","input_modalities":["text","image"],"output_modalities":["text"]}`, adminmodel.ProviderModelTypeText},
		{"vision chat architecture", `{"architecture":{"modality":"text+image->text","output_modalities":["text"]}}`, adminmodel.ProviderModelTypeText},
		{"image generation", `{"input_modalities":["text"],"output_modalities":["image"]}`, adminmodel.ProviderModelTypeImage},
		{"explicit transcription type", `{"type":"transcription","input_modalities":["audio"],"output_modalities":["text"]}`, adminmodel.ProviderModelTypeAudio},
		{"legacy image hint", `{"modality":"image"}`, adminmodel.ProviderModelTypeImage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var card openAIModelCard
			if err := json.Unmarshal([]byte(tt.card), &card); err != nil {
				t.Fatal(err)
			}
			if got := inferUpstreamModelCardType(card); got != tt.want {
				t.Fatalf("model type = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveModelsURL_AliRootBaseURLUsesCompatibleModelsEndpoint(t *testing.T) {
	got := resolveModelsURL("https://dashscope.aliyuncs.com", "ali")
	want := "https://dashscope.aliyuncs.com/compatible-mode/v1/models"
	if got != want {
		t.Fatalf("resolveModelsURL() = %q, want %q", got, want)
	}
}

func TestResolveModelsURL_AliCompatibleBaseURLKeepsModelsEndpoint(t *testing.T) {
	got := resolveModelsURL("https://dashscope.aliyuncs.com/compatible-mode/v1", "ali")
	want := "https://dashscope.aliyuncs.com/compatible-mode/v1/models"
	if got != want {
		t.Fatalf("resolveModelsURL() = %q, want %q", got, want)
	}
}

func TestResolveModelsURL_OpenAIRootBaseURLUsesV1ModelsEndpoint(t *testing.T) {
	got := resolveModelsURL("https://api.openai.com", "openai")
	want := "https://api.openai.com/v1/models"
	if got != want {
		t.Fatalf("resolveModelsURL() = %q, want %q", got, want)
	}
}

func TestResolveModelsURL_DeepSeekRootBaseURLUsesModelsEndpoint(t *testing.T) {
	got := resolveModelsURL("https://api.deepseek.com", "deepseek")
	want := "https://api.deepseek.com/models"
	if got != want {
		t.Fatalf("resolveModelsURL() = %q, want %q", got, want)
	}
}

func TestSameModelListOrigin(t *testing.T) {
	tests := []struct {
		left, right string
		want        bool
	}{
		{"https://api.example.com/v1/models", "https://api.example.com/other", true},
		{"https://api.example.com/v1/models", "https://api.example.com:443/other", true},
		{"https://api.example.com/v1/models", "http://api.example.com/other", false},
		{"https://api.example.com/v1/models", "https://other.example.com/other", false},
		{"https://api.example.com/v1/models", "https://api.example.com:8443/other", false},
	}
	for _, tt := range tests {
		t.Run(tt.left+" -> "+tt.right, func(t *testing.T) {
			left, err := url.Parse(tt.left)
			if err != nil {
				t.Fatal(err)
			}
			right, err := url.Parse(tt.right)
			if err != nil {
				t.Fatal(err)
			}
			if got := sameModelListOrigin(left, right); got != tt.want {
				t.Fatalf("sameModelListOrigin() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFetchChannelModelsDetailedUsesOverrideAndBlocksCrossOriginRedirect(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&adminmodel.ProviderModel{}); err != nil {
		t.Fatalf("migrate provider models: %v", err)
	}
	if err := db.Create(&adminmodel.ProviderModel{Provider: "openai", Model: "gpt-test", Status: adminmodel.ProviderModelStatusActive}).Error; err != nil {
		t.Fatalf("seed provider model: %v", err)
	}
	previousDB := adminmodel.DB
	adminmodel.DB = db
	t.Cleanup(func() { adminmodel.DB = previousDB })

	t.Run("uses custom list address", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/custom/models" {
				t.Errorf("request path = %q", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = fmt.Fprint(w, `{"data":[{"id":"gpt-test"}]}`)
		}))
		defer server.Close()

		rows, trace, err := fetchChannelModelsDetailed(context.Background(), "openai", "test-key", server.URL, server.URL+"/custom/models", "")
		if err != nil {
			t.Fatalf("fetchChannelModelsDetailed() error = %v", err)
		}
		if trace.ModelsURL != server.URL+"/custom/models" {
			t.Fatalf("models URL = %q", trace.ModelsURL)
		}
		if len(rows) != 1 || rows[0].Model != "gpt-test" || rows[0].Selected {
			t.Fatalf("fetched candidates = %#v, want one unselected model", rows)
		}
	})

	t.Run("does not follow cross origin redirects", func(t *testing.T) {
		var redirected bool
		destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirected = true
		}))
		defer destination.Close()
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, destination.URL+"/models", http.StatusFound)
		}))
		defer origin.Close()

		_, _, err := fetchChannelModelsDetailed(context.Background(), "openai", "test-key", origin.URL, "", "")
		if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
			t.Fatalf("fetchChannelModelsDetailed() error = %v, want HTTP 302", err)
		}
		if redirected {
			t.Fatal("model list request followed a cross-origin redirect")
		}
	})
}

func TestNormalizeChannelModelTypeHintRecognizesEmbedding(t *testing.T) {
	if got := normalizeChannelModelTypeHint("text embedding model"); got != adminmodel.ProviderModelTypeEmbedding {
		t.Fatalf("normalizeChannelModelTypeHint() = %q, want embedding", got)
	}
}
