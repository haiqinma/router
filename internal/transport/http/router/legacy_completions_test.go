package router

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLegacyCompletionsRoutesUseNotImplementedHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)
	SetApiRouter(engine)
	want := map[string]bool{
		"/v1/completions":            false,
		"/api/v1/public/completions": false,
	}
	for _, route := range engine.Routes() {
		if _, exists := want[route.Path]; !exists || route.Method != http.MethodPost {
			continue
		}
		if !strings.HasSuffix(route.Handler, ".RelayNotImplemented") {
			t.Errorf("legacy endpoint %s uses handler %s", route.Path, route.Handler)
		}
		want[route.Path] = true
	}
	for endpoint, registered := range want {
		if !registered {
			t.Errorf("legacy endpoint %s has no explicit response", endpoint)
		}
	}
}
