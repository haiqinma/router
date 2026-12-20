package router

import (
	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/internal/admin/controller"
	channel "github.com/yeying-community/router/internal/admin/controller/channel"
	"github.com/yeying-community/router/internal/transport/http/middleware"
)

func SetRelayRouter(engine *gin.Engine) {
	engine.Use(middleware.CORS())
	// Negotiate the supported transport before body-based token distribution.
	// This GET never relays inference; POST retains its normal authentication.
	engine.GET("/v1/responses", controller.ResponsesHTTPTransport)

	modelsRouter := engine.Group("/v1/models")
	modelsRouter.Use(middleware.TokenAuth())
	{
		modelsRouter.GET("", controller.ListModels)
		modelsRouter.GET("/:model", controller.RetrieveModel)
	}

	// Provider catalog discovery is useful to OpenRouter/LiteLLM-style clients.
	// Keep the existing token-authenticated catalog handler and expose it beside
	// the standard model endpoints.
	providerCatalogRouter := engine.Group("/v1/providers")
	providerCatalogRouter.Use(middleware.TokenAuth())
	providerCatalogRouter.GET("/models", channel.GetPublicProviderModels)

	relayV1Router := engine.Group("/v1")
	relayV1Router.Use(middleware.RelayLogger(), middleware.TokenAuth())
	modelRelayRouter := relayV1Router.Group("")
	modelRelayRouter.Use(middleware.RelayAdmissionLimit(), middleware.Distribute())
	registerModelRelayRoutes(relayV1Router, modelRelayRouter, controller.Relay, controller.RelayNotImplemented)
}
