package middleware

import (
	"bytes"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
)

// SignupReply wraps only the two non-streaming signup routes, inside gzip
// but outside audit and rate limiting. Audit sees the original result.
func SignupReply() gin.HandlerFunc {
	return func(c *gin.Context) {
		original := c.Writer
		reply := &signupWriter{ResponseWriter: original, status: http.StatusOK}
		c.Writer = reply
		defer func() {
			c.Writer = original
			if recover() != nil {
				common.SysLog(common.LogText("signup panic: request_id=%s", panicRequestID(c)))
				reply.status = http.StatusInternalServerError
				c.Abort()
			}
			var result struct {
				Success bool `json:"success"`
			}
			if reply.status >= 200 && reply.status < 300 && common.Unmarshal(reply.body.Bytes(), &result) == nil && result.Success {
				original.WriteHeader(reply.status)
				_, _ = original.Write(reply.body.Bytes())
				return
			}
			status := http.StatusOK
			if reply.status == http.StatusTooManyRequests {
				status = reply.status
			}
			c.Header("Content-Length", "")
			c.Header("Content-Type", "application/json; charset=utf-8")
			c.JSON(status, gin.H{"success": false, "code": "SIGNUP_NOT_COMPLETED", "message": i18n.T(c, i18n.MsgSignupNotCompleted)})
		}()
		c.Next()
	}
}

// Delay even AbortWithStatus and Flush until the public response is known.
// Headers stay on the original writer so session cookies and Retry-After survive.
type signupWriter struct {
	gin.ResponseWriter
	body    bytes.Buffer
	status  int
	written bool
}

func (w *signupWriter) WriteHeader(code int) {
	if !w.written && code > 0 {
		w.status = code
	}
}
func (w *signupWriter) WriteHeaderNow() { w.written = true }
func (w *signupWriter) Flush()          { w.WriteHeaderNow() }
func (w *signupWriter) Written() bool   { return w.written }
func (w *signupWriter) Status() int     { return w.status }
func (w *signupWriter) Size() int {
	if !w.written {
		return -1
	}
	return w.body.Len()
}
func (w *signupWriter) Write(p []byte) (int, error) { w.WriteHeaderNow(); return w.body.Write(p) }
func (w *signupWriter) WriteString(s string) (int, error) {
	w.WriteHeaderNow()
	return w.body.WriteString(s)
}
