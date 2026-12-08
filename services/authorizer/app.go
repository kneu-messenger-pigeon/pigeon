package main

import (
	"context"
	"fmt"
	"github.com/berejant/go-kneu"
	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/segmentio/kafka-go"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

const ExitCodeMainError = 1

// shutdownTimeout bounds the wait for the requests in progress once ctx is done. A login in progress
// waits for the KNEU API and then writes its event to Kafka: give it time to finish.
var shutdownTimeout = 20 * time.Second

// runApp serves the authorizer until ctx is done, then lets the requests in progress finish
// and closes the writer, which writes the events they gave it.
func runApp(ctx context.Context, out io.Writer) error {
	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}

	config, err := loadConfig(envFilename)
	if err != nil {
		return err
	}

	// listen before anything starts: a wrong LISTEN fails at once
	listener, err := net.Listen("tcp", config.listenAddress)
	if err != nil {
		return err
	}

	victoriametricsinit.InitMetrics("authorizer")

	gin.SetMode(gin.ReleaseMode)

	writer := &kafka.Writer{
		Addr:        kafka.TCP(config.kafkaHost),
		Topic:       events.AuthorizedUsersTopic,
		Balancer:    &kafka.LeastBytes{},
		Compression: events.WriterCompression,
	}
	// deferred before serve returns: the requests in progress have written to it by then
	defer writer.Close()

	apiController := &ApiController{
		out:    out,
		config: config,
		writer: writer,
		oauthClient: &kneu.OauthClient{
			BaseUri:      config.kneuBaseUri,
			ClientId:     config.kneuClientId,
			ClientSecret: config.kneuClientSecret,
		},
		apiClientFactory: func(token string) kneu.ApiClientInterface {
			return &kneu.ApiClient{
				BaseUri:     config.kneuBaseUri,
				AccessToken: token,
			}
		},

		countCache: NewCountCache(1),
	}

	apiController.apiClientFactory("test")

	return serve(ctx, out, listener, apiController.setupRouter())
}

// serve answers on listener until ctx is done, then lets the requests in progress finish within
// shutdownTimeout. It returns the error of the server, which closes listener; after ctx is done,
// requests still in progress after shutdownTimeout are not a failure: they are cut when the process exits.
func serve(ctx context.Context, out io.Writer, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler}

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
	if err := server.Shutdown(shutdownCtx); err != nil {
		_, _ = fmt.Fprintf(out, "Requests still in progress after %s are cut: %v\n", shutdownTimeout, err)
	}
	<-served // http.ErrServerClosed, once Shutdown is called
	return nil
}

func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		_, _ = fmt.Fprintln(errStream, err)
	}

	if err != nil {
		return ExitCodeMainError
	}

	return 0
}
