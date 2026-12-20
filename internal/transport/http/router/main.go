package router

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/internal/transport/http/middleware"
)

func SetRouter(engine *gin.Engine) {
	engine.Use(middleware.CORS())
	registerHealthRoutes(engine)

	SetApiRouter(engine)
	if common.DisableOpenAICompat {
		logger.SysLog("OpenAI-compatible routes disabled via feature.disable_openai_compat")
	} else {
		SetDashboardRouter(engine)
		SetRelayRouter(engine)
	}

	frontendBaseURL := common.FrontendBaseURL
	if frontendBaseURL == "" {
		return
	}

	frontendBaseURL = strings.TrimSuffix(frontendBaseURL, "/")
	engine.NoRoute(func(c *gin.Context) {
		// Unknown API paths must remain API errors. Redirecting them to the
		// frontend makes removed or mistyped endpoints appear to be available
		// and can turn a JSON request into an HTML response.
		if strings.HasPrefix(c.Request.URL.Path, "/v1/") || strings.HasPrefix(c.Request.URL.Path, "/api/v1/") {
			c.Status(http.StatusNotFound)
			return
		}
		c.Redirect(http.StatusMovedPermanently, fmt.Sprintf("%s%s", frontendBaseURL, c.Request.RequestURI))
	})
}
