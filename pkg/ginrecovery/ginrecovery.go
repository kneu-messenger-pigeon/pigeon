// Package ginrecovery is the recovery of the gin routers of the services, whose panics it writes as records of
// pkg/logging; that package does not import gin.
package ginrecovery

import (
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
)

// New returns the middleware that answers 500 to a request whose handler panics and writes the panic as an ERROR
// record of log, "request panicked", with the method, the path (not the query, which may hold a secret, as the
// state of a login), the error and the stack. gin prints nothing: without it, net/http would print the panic as
// plain text on stderr and drop the connection. A panic of a connection that is gone (a broken pipe, a reset,
// http.ErrAbortHandler) is left to gin, which aborts the request with no answer and no record.
func New(log *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, err any) {
		log.Error("request panicked",
			"method", c.Request.Method, "path", c.Request.URL.Path, "error", err, "stack", string(debug.Stack()),
		)
		c.AbortWithStatus(http.StatusInternalServerError)
	})
}
