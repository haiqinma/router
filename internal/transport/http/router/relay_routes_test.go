package router

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestStandardAndPublicRelayRouteSetsMatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)
	SetApiRouter(engine)

	standard := make(map[string]struct{})
	public := make(map[string]struct{})
	for _, route := range engine.Routes() {
		if !strings.Contains(route.Handler, ".Relay") {
			continue
		}
		key := route.Method + " " + route.Path
		switch {
		case strings.HasPrefix(route.Path, "/v1/") &&
			!strings.HasPrefix(route.Path, "/v1/models") &&
			!strings.HasPrefix(route.Path, "/v1/providers") &&
			!(route.Path == "/v1/responses" && route.Method == http.MethodGet):
			standard[strings.TrimPrefix(key, route.Method+" /v1")] = struct{}{}
		case strings.HasPrefix(route.Path, "/api/v1/public/") &&
			!strings.HasPrefix(route.Path, "/api/v1/public/models") &&
			!strings.HasPrefix(route.Path, "/api/v1/public/providers"):
			public[strings.TrimPrefix(key, route.Method+" /api/v1/public")] = struct{}{}
		}
	}

	if len(standard) != len(public) {
		t.Fatalf("standard relay route count = %d, public relay route count = %d", len(standard), len(public))
	}
	for route := range standard {
		if _, ok := public[route]; !ok {
			t.Fatalf("public relay route set is missing %s", route)
		}
	}
}
