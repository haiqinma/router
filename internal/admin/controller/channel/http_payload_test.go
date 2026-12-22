package channel

import (
	"net/http"
	"testing"
)

func TestSanitizeHTTPHeadersForLogHidesProviderKeys(t *testing.T) {
	headers := http.Header{}
	headers.Set("X-Goog-Api-Key", "google-secret")
	headers.Set("Proxy-Authorization", "Bearer proxy-secret")
	headers.Set("X-Request-Id", "trace-123")
	got := sanitizeHTTPHeadersForLog(headers)
	if got["X-Goog-Api-Key"] != "***" || got["Proxy-Authorization"] != "Bearer ***" || got["X-Request-Id"] != "trace-123" {
		t.Fatalf("unexpected sanitized headers: %v", got)
	}
}
