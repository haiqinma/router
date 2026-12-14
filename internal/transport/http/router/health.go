package router

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/internal/admin/model"
)

const dependencyHealthCheckTimeout = time.Second

type dependencyHealthCheck func(context.Context) error

func registerHealthRoutes(engine *gin.Engine) {
	engine.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "alive"})
	})
	engine.GET("/readyz", newReadinessHandler(pingPostgres, pingRedis))
}

func newReadinessHandler(postgresCheck dependencyHealthCheck, redisCheck dependencyHealthCheck) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), dependencyHealthCheckTimeout)
		defer cancel()

		// Give each probe the full deadline even when the other dependency stalls.
		postgresResult := make(chan bool, 1)
		go func() { postgresResult <- postgresCheck(ctx) == nil }()
		redisReady := redisCheck(ctx) == nil
		postgresReady := <-postgresResult
		code, status := http.StatusOK, "ready"
		if !postgresReady || !redisReady {
			code, status = http.StatusServiceUnavailable, "not_ready"
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(code, gin.H{
			"status":       status,
			"dependencies": gin.H{"postgres": postgresReady, "redis": redisReady},
		})
	}
}

func pingPostgres(ctx context.Context) error {
	if model.DB == nil {
		return errors.New("PostgreSQL is not initialized")
	}
	db, err := model.DB.DB()
	if err != nil {
		return err
	}
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	if model.LOG_DB == model.DB {
		return nil
	}
	if model.LOG_DB == nil {
		return errors.New("log database is not initialized")
	}
	logDB, err := model.LOG_DB.DB()
	if err != nil {
		return err
	}
	return logDB.PingContext(ctx)
}

func pingRedis(ctx context.Context) error {
	if !common.RedisEnabled || common.RDB == nil {
		return errors.New("Redis is not initialized")
	}
	return common.RDB.Ping(ctx).Err()
}
