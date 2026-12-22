package relay

import (
	"fmt"
	. "github.com/smartystreets/goconvey/convey"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/apitype"
	"github.com/yeying-community/router/internal/relay/meta"
	"testing"
)

func TestGetAdaptor(t *testing.T) {
	Convey("get adaptor", t, func() {
		for i := 0; i < apitype.Dummy; i++ {
			a := GetAdaptor(i)
			So(a, ShouldNotBeNil)
		}
	})
}

func TestMiniMaxAdaptorHasProviderIdentity(t *testing.T) {
	a := GetAdaptor(apitype.MiniMax)
	if a == nil || a.GetChannelName() != "minimax" {
		t.Fatalf("MiniMax adaptor = %T", a)
	}
	if got := fmt.Sprintf("%T", a); got != "*minimax.Adaptor" {
		t.Fatalf("MiniMax must own its adaptor, got %s", got)
	}
}

func TestGetAdaptorForMetaUsesExplicitEndpointBinding(t *testing.T) {
	for _, kind := range []string{
		adminmodel.ChannelEndpointAdapterChatCompletions,
		adminmodel.ChannelEndpointAdapterMessages,
		adminmodel.ChannelEndpointAdapterResponses,
		adminmodel.ChannelEndpointAdapterEmbeddings,
	} {
		a := GetAdaptorForMeta(&meta.Meta{APIType: apitype.OpenAI, EndpointAdapter: kind})
		if a == nil {
			t.Fatalf("GetAdaptorForMeta(%q) returned nil", kind)
		}
	}
	if a := GetAdaptorForMeta(&meta.Meta{APIType: apitype.OpenAI, EndpointAdapter: "unknown"}); a != nil {
		t.Fatalf("unknown endpoint adapter silently fell back to %T", a)
	}
	for _, binding := range []string{"", "legacy", "realtime"} {
		if a := GetAdaptorForMeta(&meta.Meta{APIType: apitype.OpenAI, EndpointAdapter: binding}); a != nil {
			t.Fatalf("invalid binding %q selected %T", binding, a)
		}
	}
	if a := GetAdaptorForMeta(&meta.Meta{EndpointAdapter: "awsclaude", EndpointAuthMode: "bearer"}); a != nil {
		t.Fatalf("unsupported SDK authentication override selected %T", a)
	}
}
