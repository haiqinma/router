package channel

import "testing"

func TestNormalizeProtocolNameDoesNotRestoreRemovedProtocolAliases(t *testing.T) {
	if got := NormalizeProtocolName("openai-compatible"); got != "openai-compatible" {
		t.Fatalf("NormalizeProtocolName(openai-compatible) = %q", got)
	}
	if got := NormalizeProtocolName("49"); got != "49" {
		t.Fatalf("NormalizeProtocolName(49) = %q, want removed numeric identity unchanged", got)
	}
}

func TestRemovedAndUnknownProtocolsHaveNoAdapter(t *testing.T) {
	for _, value := range []string{"gemini-openai-compatible", "51", "doubao", "unknown-provider"} {
		if got := TypeByProtocol(value); got != Unknown {
			t.Fatalf("%q resolved to %d", value, got)
		}
	}
	for _, protocol := range []int{0, 49, 50, 51, 999} {
		if got := ToAPIType(protocol); got != -1 {
			t.Fatalf("protocol %d resolved to API type %d", protocol, got)
		}
	}
}
