package relay

import (
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/internal/relay/adaptor"
	"github.com/yeying-community/router/internal/relay/meta"
	"github.com/yeying-community/router/internal/relay/model"
)

// boundProviderAdaptor selects a provider implementation independently of the
// channel connection defaults. The original metadata retains channel identity.
type boundProviderAdaptor struct {
	adaptor.Adaptor
	protocol int
	apiType  int
}

func (a *boundProviderAdaptor) bindingMeta(m *meta.Meta) *meta.Meta {
	bound := *m
	bound.ChannelProtocol = a.protocol
	bound.APIType = a.apiType
	return &bound
}

func (a *boundProviderAdaptor) Init(m *meta.Meta) {
	a.Adaptor.Init(a.bindingMeta(m))
}

func (a *boundProviderAdaptor) GetRequestURL(m *meta.Meta) (string, error) {
	url, err := a.Adaptor.GetRequestURL(a.bindingMeta(m))
	if err != nil {
		return "", err
	}
	return adaptor.ApplyEndpointRequestURL(m, url)
}

func (a *boundProviderAdaptor) SetupRequestHeader(c *gin.Context, req *http.Request, m *meta.Meta) error {
	if err := a.Adaptor.SetupRequestHeader(c, req, a.bindingMeta(m)); err != nil {
		return err
	}
	return adaptor.ApplyEndpointRequestHeaders(req, m)
}

func (a *boundProviderAdaptor) DoRequest(c *gin.Context, m *meta.Meta, body io.Reader) (*http.Response, error) {
	return a.Adaptor.DoRequest(c, a.bindingMeta(m), body)
}

func (a *boundProviderAdaptor) DoResponse(c *gin.Context, resp *http.Response, m *meta.Meta) (*model.Usage, *model.ErrorWithStatusCode) {
	return a.Adaptor.DoResponse(c, resp, a.bindingMeta(m))
}
