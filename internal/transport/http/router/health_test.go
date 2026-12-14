package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestReadinessRequiresPostgresAndRedis(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		postgresErr  error
		redisErr     error
		wantStatus   int
		wantState    string
		wantPostgres bool
		wantRedis    bool
	}{
		{
			name:         "all required dependencies are ready",
			wantStatus:   http.StatusOK,
			wantState:    "ready",
			wantPostgres: true,
			wantRedis:    true,
		},
		{
			name:         "postgres is unavailable",
			postgresErr:  errors.New("database unavailable"),
			wantStatus:   http.StatusServiceUnavailable,
			wantState:    "not_ready",
			wantPostgres: false,
			wantRedis:    true,
		},
		{
			name:         "redis is unavailable",
			redisErr:     errors.New("redis unavailable"),
			wantStatus:   http.StatusServiceUnavailable,
			wantState:    "not_ready",
			wantPostgres: true,
			wantRedis:    false,
		},
		{
			name:         "both dependencies are unavailable",
			postgresErr:  errors.New("database unavailable"),
			redisErr:     errors.New("redis unavailable"),
			wantStatus:   http.StatusServiceUnavailable,
			wantState:    "not_ready",
			wantPostgres: false,
			wantRedis:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := gin.New()
			engine.GET("/readyz", newReadinessHandler(
				func(context.Context) error { return tt.postgresErr },
				func(context.Context) error { return tt.redisErr },
			))
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", response.Code, tt.wantStatus)
			}

			body := struct {
				Status       string          `json:"status"`
				Dependencies map[string]bool `json:"dependencies"`
			}{}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if body.Status != tt.wantState {
				t.Fatalf("status = %q, want %q", body.Status, tt.wantState)
			}
			if got, ok := body.Dependencies["postgres"]; !ok || got != tt.wantPostgres {
				t.Fatalf("postgres ready = %t, want %t", body.Dependencies["postgres"], tt.wantPostgres)
			}
			if got, ok := body.Dependencies["redis"]; !ok || got != tt.wantRedis {
				t.Fatalf("redis ready = %t, want %t", body.Dependencies["redis"], tt.wantRedis)
			}
		})
	}
}
