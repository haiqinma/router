package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
)

func TestRemovedCompletionsRoutesAreNotRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)
	SetApiRouter(engine)
	for _, route := range engine.Routes() {
		if route.Method == http.MethodPost &&
			(route.Path == "/v1/completions" || route.Path == "/api/v1/public/completions") {
			t.Fatalf("legacy completions route %s must not be registered", route.Path)
		}
	}
	for _, path := range []string{"/v1/completions", "/api/v1/public/completions"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, nil)
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("legacy completions path %s returned %d, want 404", path, recorder.Code)
		}
	}
}

func TestRemovedCompletionsStay404WithFrontendFallback(t *testing.T) {
	frontendBaseURL := common.FrontendBaseURL
	disableOpenAICompat := common.DisableOpenAICompat
	common.FrontendBaseURL = "http://frontend.example"
	common.DisableOpenAICompat = true
	defer func() {
		common.FrontendBaseURL = frontendBaseURL
		common.DisableOpenAICompat = disableOpenAICompat
	}()

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRouter(engine)
	for _, path := range []string{"/v1/completions", "/api/v1/public/completions"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, path, nil)
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("unknown API path %s returned %d, want 404", path, recorder.Code)
		}
	}
}
