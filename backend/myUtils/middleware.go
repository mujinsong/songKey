package myUtils

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"songKey/constants"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/utils"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
)

var fallbackReqSeq uint64

func generateRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	seq := atomic.AddUint64(&fallbackReqSeq, 1)
	return fmt.Sprintf("req-%d-%d", time.Now().UnixNano(), seq)
}

func sanitizeRequestID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 128 {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] >= 0x7f {
			return ""
		}
	}
	return trimmed
}

// RequestLoggerMiddleware attaches or forwards X-Request-ID and emits structured access logs.
func RequestLoggerMiddleware(ctx context.Context, c *app.RequestContext) {
	reqID := sanitizeRequestID(string(c.GetHeader("X-Request-ID")))
	if reqID == "" {
		reqID = generateRequestID()
	}
	c.Header("X-Request-ID", reqID)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Set("request_id", reqID)

	start := time.Now()
	c.Next(ctx)

	log.Printf("[HTTP] method=%s path=%s status=%d latency=%s req_id=%s",
		string(c.Method()),
		string(c.Path()),
		c.Response.StatusCode(),
		time.Since(start).Round(time.Microsecond),
		reqID,
	)
}

// GlobalErrorHandler catches errors attached to RequestContext and writes a structured JSON response.
func GlobalErrorHandler(ctx context.Context, c *app.RequestContext) {
	c.Next(ctx)

	if len(c.Errors) == 0 {
		return
	}

	hertzErr := c.Errors[0]
	var err error = hertzErr
	if unwrapped := hertzErr.Unwrap(); unwrapped != nil {
		err = unwrapped
	}
	if inner := errors.Unwrap(err); inner != nil {
		err = inner
	}

	msg := "internal server error"
	if err != nil {
		msg = err.Error()
	}
	log.Printf("request error [%s %s]: %v", string(c.Method()), string(c.Path()), msg)
	if len(c.Response.Body()) > 0 {
		return
	}

	c.JSON(consts.StatusBadRequest, utils.H{
		"status_code": constants.INVALID_PARAMS,
		"code":        constants.INVALID_PARAMS,
		"status_msg":  msg,
		"message":     msg,
	})
}

// CORSMiddleware enables cross-origin requests for frontend tooling, MCP clients, and API consumers.
func CORSMiddleware(ctx context.Context, c *app.RequestContext) {
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With, X-Request-ID, Mcp-Session-Id, MCP-Protocol-Version")
	c.Header("Access-Control-Expose-Headers", "X-Request-ID, Mcp-Session-Id, MCP-Protocol-Version")

	if string(c.Method()) == "OPTIONS" {
		c.AbortWithStatus(consts.StatusNoContent)
		return
	}
	c.Next(ctx)
}
