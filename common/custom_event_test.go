package common

import (
	"errors"
	"io"
	"net/http/httptest"
	"testing"
)

type failingEventWriter struct {
	remaining int
}

func (writer *failingEventWriter) Write(data []byte) (int, error) {
	if writer.remaining == 0 {
		return 0, io.ErrClosedPipe
	}
	writer.remaining--
	return len(data), nil
}

func TestCustomEventPropagatesPayloadAndDelimiterWriteErrors(t *testing.T) {
	for _, successfulWrites := range []int{0, 1} {
		err := encode(&failingEventWriter{remaining: successfulWrites}, CustomEvent{Data: "data: {}"})
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("successful writes=%d, error=%v, want closed pipe", successfulWrites, err)
		}
	}
}

func TestCustomEventKeepsSSEPayloadFormat(t *testing.T) {
	writer := httptest.NewRecorder()
	if err := (CustomEvent{Data: "data: {\n\"text\":\"hello\"}"}).Render(writer); err != nil {
		t.Fatal(err)
	}
	if got, want := writer.Body.String(), "data: {\ndata:\"text\":\"hello\"}\n\n"; got != want {
		t.Fatalf("encoded event=%q, want %q", got, want)
	}
}
