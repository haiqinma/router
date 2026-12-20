package common

import "testing"

func TestParseSSEEvent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		event string
		data  string
	}{
		{name: "multiline data", lines: []string{"event: previous", "event: response.completed", "data:{", "data:  \"ok\": true", "data:}"}, event: "response.completed", data: "{\n \"ok\": true\n}"},
		{name: "empty data fields", lines: []string{"data: first", "data", "data:last"}, data: "first\n\nlast"},
		{name: "comments and metadata", lines: []string{": keepalive", "id: 19", "retry: 1000", "data: payload"}, data: "payload"},
		{name: "carriage returns", lines: []string{"event: message\r", "data: payload\r"}, event: "message", data: "payload"},
		{name: "preserved event spaces", lines: []string{"event:  named "}, event: " named "},
		{name: "no fields"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event, data := ParseSSEEvent(tc.lines)
			if event != tc.event || data != tc.data {
				t.Fatalf("event=%q data=%q, want event=%q data=%q", event, data, tc.event, tc.data)
			}
		})
	}
}
