package main

import (
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
)

// recovery answers 500 to a request whose handler panics and writes the panic as an ERROR record of log, with
// its stack. gin prints nothing: without it, net/http would print the panic as plain text on stderr and drop
// the connection.
func recovery(log *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, err any) {
		log.Error("request panicked",
			"method", c.Request.Method, "path", c.Request.URL.Path, "error", err, "stack", string(debug.Stack()),
		)
		c.AbortWithStatus(http.StatusInternalServerError)
	})
}
