package helper

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/yeying-community/router/common/random"
)

func Interface2String(inter interface{}) string {
	switch inter := inter.(type) {
	case string:
		return inter
	case int:
		return fmt.Sprintf("%d", inter)
	case float64:
		return fmt.Sprintf("%f", inter)
	}
	return "Not Implemented"
}

func GenTraceID() string {
	return GetTimeString() + random.GetRandomNumberString(8)
}

func SetTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, TraceIDKey, id)
}

func GetTraceID(ctx context.Context) string {
	rawTraceID := ctx.Value(TraceIDKey)
	if rawTraceID == nil {
		return ""
	}
	return rawTraceID.(string)
}

func GetResponseID(c *gin.Context) string {
	logID := c.GetString(TraceIDKey)
	return fmt.Sprintf("chatcmpl-%s", logID)
}

func AssignOrDefault(value string, defaultValue string) string {
	if len(value) != 0 {
		return value
	}
	return defaultValue
}

func MessageWithTraceID(message string, id string) string {
	return fmt.Sprintf("%s (trace id: %s)", message, id)
}

func Float64PtrMax(p *float64, maxValue float64) *float64 {
	if p == nil {
		return nil
	}
	if *p > maxValue {
		return &maxValue
	}
	return p
}

func Float64PtrMin(p *float64, minValue float64) *float64 {
	if p == nil {
		return nil
	}
	if *p < minValue {
		return &minValue
	}
	return p
}
