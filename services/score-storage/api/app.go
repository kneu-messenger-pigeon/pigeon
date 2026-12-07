package api

import (
	"context"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"io"
	"net"
	"net/http"
	"time"
)

// shutdownTimeout bounds the wait for the requests in progress once ctx is done.
var shutdownTimeout = 10 * time.Second

// Serve answers the score API of Redis on listener until ctx is done, then lets the requests
// in progress finish. It returns the error of the server, which closes listener.
func Serve(ctx context.Context, out io.Writer, listener net.Listener, redisClient *redis.Client) error {
	gin.SetMode(gin.ReleaseMode)
	server := &http.Server{
		// the reads of Redis do not end with ctx: a request in progress at shutdown can finish
		Handler: setupRouter(out, NewStorage(redisClient, context.Background())),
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
