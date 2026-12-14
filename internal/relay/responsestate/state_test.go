package responsestate

import (
	"context"
	"testing"

	"github.com/yeying-community/router/internal/testutil"
)

func TestAnalyzeRequestBodyDetectsPreviousResponseAndToolOutput(t *testing.T) {
	raw := []byte(`{
		"model":"gpt-5.4",
		"previous_response_id":"resp_prev",
		"input":[
			{"type":"message","role":"user","content":"hello"},
			{"type":"function_call_output","call_id":"call_123","output":"ok"}
		]
	}`)

	state := AnalyzeRequestBody(raw)
	if state.PreviousResponseID != "resp_prev" {
		t.Fatalf("PreviousResponseID = %q, want resp_prev", state.PreviousResponseID)
	}
	if !state.HasToolOutput {
		t.Fatal("HasToolOutput = false, want true")
	}
	if !IsStatefulRequestBody(raw) {
		t.Fatal("IsStatefulRequestBody = false, want true")
	}
}

func TestSharedResponseRouteBindings(t *testing.T) {
	server := testutil.UseRedis(t)
	ctx := context.Background()
	StoreRoutes([]string{" resp_1 ", "item_1"}, " channel-1 ")
	id, conflict, err := LookupRoutes(ctx, []string{"missing", "resp_1", "item_1"})
	if id != "channel-1" || conflict || err != nil {
		t.Fatalf("lookup = %q, %t, %v", id, conflict, err)
	}
	StoreRoute("resp_2", "channel-2")
	if _, conflict, err := LookupRoutes(ctx, []string{"item_1", "resp_2"}); !conflict || err != nil {
		t.Fatalf("conflicting bindings = %t, %v", conflict, err)
	}
	server.FastForward(defaultResponseRouteTTL)
	if id, _, err := LookupRoutes(ctx, []string{"resp_1"}); id != "" || err != nil {
		t.Fatalf("expired binding = %q, %v", id, err)
	}
	server.Close()
	if _, _, err := LookupRoutes(ctx, []string{"resp_1"}); err == nil {
		t.Fatal("Redis outage must surface as an error")
	}
}

func TestExtractResponseID(t *testing.T) {
	if got := ExtractResponseID([]byte(`{"id":"resp_abc","object":"response"}`)); got != "resp_abc" {
		t.Fatalf("ExtractResponseID = %q, want resp_abc", got)
	}
}
