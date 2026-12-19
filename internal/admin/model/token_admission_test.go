package model

import "testing"

func TestResolveTokenAdmissionLimit(t *testing.T) {
	zero := int64(0)
	four := int64(4)
	six := int64(6)
	tests := []struct {
		name        string
		serverLimit int64
		tokenLimit  *int64
		want        int64
	}{
		{name: "no server or token limit", want: 0},
		{name: "omitted token limit inherits server", serverLimit: 10, want: 10},
		{name: "zero token limit inherits server", serverLimit: 10, tokenLimit: &zero, want: 10},
		{name: "token can tighten server limit", serverLimit: 10, tokenLimit: &four, want: 4},
		{name: "token cannot loosen server limit", serverLimit: 4, tokenLimit: &six, want: 4},
		{name: "token can set a limit without server ceiling", tokenLimit: &six, want: 6},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			if got := ResolveTokenAdmissionLimit(testCase.serverLimit, testCase.tokenLimit); got != testCase.want {
				t.Fatalf("ResolveTokenAdmissionLimit(%d, %v)=%d, want %d", testCase.serverLimit, testCase.tokenLimit, got, testCase.want)
			}
		})
	}
}
