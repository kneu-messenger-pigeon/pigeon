package main

import (
	"context"
	"github.com/berejant/go-kneu"
	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/victoriametricsinit"
	"github.com/segmentio/kafka-go"
	"io"
	"log/slog"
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
// and closes the writer, which writes the events they gave it. It logs to out, from the level of LOG_LEVEL.
func runApp(ctx context.Context, out io.Writer) error {
	envFilename := ""
	if _, err := os.Stat(".env"); err == nil {
		envFilename = ".env"
	}

	config, err := loadConfig(envFilename)
	if err != nil {
		return err
	}
	log := logging.New(out, config.logLevel)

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

	return serve(ctx, log, listener, newApiController(log, config, writer).setupRouter())
}

// newApiController returns the controller of the logins. Its KNEU clients share one HTTP client, whose timeout,
// kneu.DefaultTimeout, fails a request to KNEU that does not end in time: the login fails with the ERROR record
// of that request instead of waiting for KNEU.
func newApiController(log *slog.Logger, config Config, writer events.WriterInterface) *ApiController {
	kneuHttpClient := &http.Client{Timeout: kneu.DefaultTimeout}

	return &ApiController{
		log:    log,
		config: config,
		writer: writer,
		oauthClient: &kneu.OauthClient{
			BaseUri:      config.kneuBaseUri,
			ClientId:     config.kneuClientId,
			ClientSecret: config.kneuClientSecret,
			HttpClient:   kneuHttpClient,
		},
		apiClientFactory: func(token string) kneu.ApiClientInterface {
			return &kneu.ApiClient{
				BaseUri:     config.kneuBaseUri,
				AccessToken: token,
				HttpClient:  kneuHttpClient,
			}
		},

		countCache: NewCountCache(1),
	}
}

// serve answers on listener until ctx is done, then lets the requests in progress finish within
// shutdownTimeout. It returns the error of the server, which closes listener; after ctx is done,
// requests still in progress after shutdownTimeout do not fail it: they are cut when the process exits, an
// ERROR record since a login among them is lost. Its start and its stop are INFO records; what the server
// reports on its error log, as a panic of handler, an ERROR record "http server error", a WARN one for a failed
// accept, which the server retries.
func serve(ctx context.Context, log *slog.Logger, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ErrorLog: logging.NewErrorLog(log, "http server error")}

	log.Info("server started", "address", listener.Addr().String())
	served := make(chan error, 1)
	go func() {
		served <- server.Serve(listener)
	}()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	startTime := time.Now()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("requests in progress cut", "timeout", shutdownTimeout.String(), "error", err)
	}
	<-served // http.ErrServerClosed, once Shutdown is called
	log.Info("server stopped", "took", time.Since(startTime).Round(time.Millisecond).String())
	return nil
}

// handleExitError logs the error that runApp returned, as a record of its own, and returns the exit code.
func handleExitError(errStream io.Writer, err error) int {
	if err != nil {
		logging.New(errStream, slog.LevelDebug).Error("service failed", "error", err)
		return ExitCodeMainError
	}

	return 0
}
