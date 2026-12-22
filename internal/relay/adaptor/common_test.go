package adaptor

import (
	"net/http"
	"testing"
)

func TestMaskHeadersHidesUpstreamCredentials(t *testing.T) {
	headers := http.Header{}
	for _, key := range []string{"Authorization", "Proxy-Authorization", "Api-Key", "X-Api-Key", "X-Goog-Api-Key"} {
		headers.Set(key, "secret")
	}
	headers.Set("X-Request-Id", "trace-123")
	masked := maskHeaders(headers)
	for key := range headers {
		if key != "X-Request-Id" && masked[key] != "***" {
			t.Errorf("credential header %s was not masked", key)
		}
	}
	if masked["X-Request-Id"] != "trace-123" {
		t.Fatal("request ID was masked")
	}
}
