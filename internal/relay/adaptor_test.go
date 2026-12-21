package relay

import (
	"fmt"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/yeying-community/router/internal/relay/apitype"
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
