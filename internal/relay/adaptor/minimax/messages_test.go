package minimax

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func TestMessagesUsageUsesFinalExplicitValues(t *testing.T) {
	for _, tt := range []struct {
		name, stream               string
		input, output, read, write int
	}{
		{"official correction", "event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":0,\"cache_read_input_tokens\":1366}}}\n\nevent: message_delta\ndata: {\"usage\":{\"input_tokens\":1252,\"output_tokens\":213,\"cache_read_input_tokens\":114}}", 1366, 213, 114, 0},
		{"zero correction", "event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":100,\"cache_creation_input_tokens\":50}}}\n\nevent: message_delta\ndata: {\"usage\":{\"output_tokens\":7,\"cache_read_input_tokens\":0,\"cache_creation_input_tokens\":0}}", 10, 7, 0, 0},
		{"omitted fields", "event: message_start\ndata: {\"message\":{\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":100,\"cache_creation_input_tokens\":50}}}\n\nevent: message_delta\ndata: {\"usage\":{\"output_tokens\":7}}", 160, 7, 100, 50},
		{"all cached", "event: message_delta\ndata: {\"usage\":{\"input_tokens\":0,\"output_tokens\":7,\"cache_read_input_tokens\":100}}", 100, 7, 100, 0},
		{"multiline", "event: message_delta\ndata: {\"usage\":{\n" + "data: \"input_tokens\":10,\"output_tokens\":7,\"cache_read_input_tokens\":100}}", 110, 7, 100, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, recorder := newTestContext(relaymode.Messages)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tt.stream))}
			usage, err := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.Messages, IsStream: true, ActualModelName: "MiniMax-M4"})
			if err != nil || usage == nil || usage.PromptTokens != tt.input || usage.CompletionTokens != tt.output || usage.TotalTokens != tt.input+tt.output {
				t.Fatalf("usage=%+v err=%+v", usage, err)
			}
			read, write := 0, 0
			if usage.PromptTokensDetails != nil {
				read = usage.PromptTokensDetails.CacheReadTokens
				write = usage.PromptTokensDetails.CacheCreationTokens
			}
			if read != tt.read || write != tt.write {
				t.Fatalf("cache=%d/%d", read, write)
			}
			if !strings.Contains(recorder.Body.String(), "message_delta") {
				t.Fatal("last event without newline was lost")
			}
		})
	}
}

type failedResponseBody struct{ closed bool }

func (b *failedResponseBody) Read([]byte) (int, error) { return 0, errors.New("upstream disconnected") }
func (b *failedResponseBody) Close() error             { b.closed = true; return nil }

func TestMessagesResponseReadFailureClosesBody(t *testing.T) {
	for _, stream := range []bool{false, true} {
		c, _ := newTestContext(relaymode.Messages)
		body := &failedResponseBody{}
		_, err := (&Adaptor{}).DoResponse(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: body}, &meta.Meta{Mode: relaymode.Messages, IsStream: stream})
		if err == nil || !body.closed {
			t.Fatalf("stream=%t err=%+v closed=%t", stream, err, body.closed)
		}
	}
}

func TestMessagesResponsePreservesSafeHeaders(t *testing.T) {
	c, recorder := newTestContext(relaymode.Messages)
	raw := `{"content":[],"usage":{"input_tokens":0,"output_tokens":0}}`
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"upstream-id"}, "Access-Control-Allow-Origin": []string{"*"}, "Content-Length": []string{"9999"}}, Body: io.NopCloser(strings.NewReader(raw))}
	usage, err := (&Adaptor{}).DoResponse(c, resp, &meta.Meta{Mode: relaymode.Messages})
	if err != nil || usage == nil || usage.TotalTokens != 0 || recorder.Body.String() != raw {
		t.Fatalf("usage=%+v err=%+v body=%s", usage, err, recorder.Body.String())
	}
	if recorder.Header().Get("X-Request-Id") != "upstream-id" || recorder.Header().Get("Access-Control-Allow-Origin") != "" || recorder.Header().Get("Content-Length") != "" {
		t.Fatalf("headers=%v", recorder.Header())
	}
}

func TestMiniMaxErrorsAreReportedByProviderAdapter(t *testing.T) {
	for _, tt := range []struct{ code, status int }{{1001, 504}, {1002, 429}, {1004, 401}, {1008, 402}, {2013, 400}, {1000, 502}} {
		raw := fmt.Sprintf(`{"base_resp":{"status_code":%d,"status_msg":"upstream rejected request"}}`, tt.code)
		c, recorder := newTestContext(relaymode.ChatCompletions)
		usage, err := (&Adaptor{}).DoResponse(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}, &meta.Meta{Mode: relaymode.ChatCompletions})
		if usage != nil || err == nil || err.StatusCode != tt.status || recorder.Body.Len() != 0 {
			t.Fatalf("code=%d usage=%+v error=%+v body=%s", tt.code, usage, err, recorder.Body.String())
		}
	}
	for _, mode := range []int{relaymode.ChatCompletions, relaymode.Messages} {
		c, recorder := newTestContext(mode)
		stream := "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"message\":\"too many requests\"}}\n\n"
		_, err := (&Adaptor{}).DoResponse(c, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(stream))}, &meta.Meta{Mode: mode, IsStream: true})
		if err == nil || err.StatusCode != 429 || recorder.Body.String() != stream {
			t.Fatalf("mode=%d error=%+v stream=%s", mode, err, recorder.Body.String())
		}
	}
}
