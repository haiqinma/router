package render

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
)

// StringDataHandler may consume a rendered SSE data line. A handler that
// transforms or delays a stream should use RawStringData to write each output
// line without invoking the handler recursively.
type StringDataHandler func(c *gin.Context, data string) bool

var stringDataHandler = struct {
	sync.RWMutex
	handler StringDataHandler
}{}

func RegisterStringDataHandler(handler StringDataHandler) {
	stringDataHandler.Lock()
	stringDataHandler.handler = handler
	stringDataHandler.Unlock()
}

func StringData(c *gin.Context, str string) {
	str = strings.TrimPrefix(str, "data: ")
	str = strings.TrimSuffix(str, "\r")
	stringDataHandler.RLock()
	handler := stringDataHandler.handler
	stringDataHandler.RUnlock()
	if handler != nil && handler(c, str) {
		return
	}
	RawStringData(c, str)
}

// RawStringData writes an SSE data line without passing through registered
// StringData handlers. It is intended for handlers that already transformed
// or filtered the payload.
func RawStringData(c *gin.Context, str string) {
	str = strings.TrimPrefix(str, "data: ")
	str = strings.TrimSuffix(str, "\r")
	c.Render(-1, common.CustomEvent{Data: "data: " + str})
	c.Writer.Flush()
}

func ObjectData(c *gin.Context, object interface{}) error {
	jsonData, err := json.Marshal(object)
	if err != nil {
		return fmt.Errorf("error marshalling object: %w", err)
	}
	StringData(c, string(jsonData))
	return nil
}

func Done(c *gin.Context) {
	StringData(c, "[DONE]")
}
