package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/internal/admin/model"
)

// Wallet identity assertion tests live in common/identity_verify_test.go.

func TestIdentityPasskeyLoginResponseIncludesEmail(t *testing.T) {
	previousSecret := config.JWTSecret
	config.JWTSecret = "test-identity-passkey-secret"
	t.Cleanup(func() { config.JWTSecret = previousSecret })

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-secret"))))
	engine.GET("/status", func(c *gin.Context) {
		completeIdentityPasskeyUserResponse(c, &model.User{
			Id: "test-user", Username: "zhangsan", Email: "person@example.com",
			Status: model.UserStatusEnabled,
		})
	})

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/status", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	var response struct {
		Data struct {
			Status string `json:"status"`
			User   struct {
				Email string `json:"email"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Data.Status != "complete" || response.Data.User.Email != "person@example.com" {
		t.Fatalf("login response status = %q, email = %q", response.Data.Status, response.Data.User.Email)
	}
}

func TestExtractAvatarURLFromNodeCredentials(t *testing.T) {
	token := testIdentityCredential(t, "AvatarCredential", map[string]any{
		"id":        "did:yeying:wid_test",
		"avatarUri": "https://avatar.example/alice.png",
	})
	credentials := []struct {
		Type         string `json:"type"`
		CredentialID string `json:"credentialId"`
		Credential   string `json:"credential"`
	}{
		{Type: "AvatarCredential", CredentialID: "avatar-1", Credential: token},
	}
	avatarURL := extractAvatarURLFromCredentials(credentials)
	if avatarURL != "https://avatar.example/alice.png" {
		t.Fatalf("avatarURL = %q", avatarURL)
	}
}

func testIdentityCredential(t *testing.T, credentialType string, subject map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"vc": map[string]any{
			"type":              []string{"VerifiableCredential", credentialType},
			"credentialSubject": subject,
		},
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return "header." + base64.RawURLEncoding.EncodeToString(payloadJSON) + ".signature"
}
