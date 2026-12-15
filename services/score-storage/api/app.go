package api

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// shutdownTimeout bounds the wait for the requests in progress once ctx is done.
var shutdownTimeout = 10 * time.Second

// Serve answers the score API of Redis on listener until ctx is done, then lets the requests
// in progress finish. It returns the error of the server, which closes listener. A request whose
// handler panics is an ERROR record of log, "request panicked", and what the server reports on its
// error log an ERROR record "http server error", a WARN one for a failed accept, which the server retries.
func Serve(ctx context.Context, log *slog.Logger, listener net.Listener, redisClient *redis.Client) error {
	gin.SetMode(gin.ReleaseMode)
	server := &http.Server{
		// the reads of Redis do not end with ctx: a request in progress at shutdown can finish
		Handler:  setupRouter(log, NewStorage(redisClient, context.Background())),
		ErrorLog: logging.NewErrorLog(log, "http server error"),
	}

	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
	}()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err := server.Shutdown(shutdownCtx)
	<-served // http.ErrServerClosed, once Shutdown is called
	return err
}
