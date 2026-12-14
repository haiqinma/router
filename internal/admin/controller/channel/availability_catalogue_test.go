package channel

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAvailabilityCatalogueRequiresCompletePages(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, first, next, param string
		fail                               bool
	}{
		{"gemini pages", "gemini", `{"models":[{"name":"models/a"}],"nextPageToken":"a/b"}`, `{"models":[{"name":"models/b"}]}`, "pageToken", false},
		{"anthropic pages", "anthropic", `{"data":[{"id":"a"}],"has_more":true,"last_id":"a/b"}`, `{"data":[{"id":"b"}],"has_more":false}`, "after_id", false},
		{"failed second page", "gemini", `{"models":[{"name":"models/a"}],"nextPageToken":"a/b"}`, "error", "pageToken", true},
		{"invalid second page", "gemini", `{"models":[{"name":"models/a"}],"nextPageToken":"a/b"}`, "{}", "pageToken", true},
		{"unknown pagination", "openai", `{"data":[{"id":"a"}],"has_more":true}`, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rows, err := fetchChannelModelsForAvailability(tc.protocol, "key", "https://fixture.example", func(r *http.Request) (*http.Response, error) {
				calls++
				body := tc.first
				if calls > 1 {
					if calls > 2 || r.URL.Query().Get(tc.param) != "a/b" {
						return nil, fmt.Errorf("invalid continuation")
					}
					body = tc.next
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			if tc.fail {
				if err == nil || len(rows) != 0 {
					t.Fatalf("partial catalogue accepted: %+v %v", rows, err)
				}
				return
			}
			if err != nil || len(rows) != 2 || rows[1].Model != "b" || calls != 2 {
				t.Fatalf("rows %+v, calls %d, err %v", rows, calls, err)
			}
		})
	}
}
