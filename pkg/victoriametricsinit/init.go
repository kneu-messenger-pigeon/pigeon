package victoriametricsinit

import (
	"fmt"
	"github.com/VictoriaMetrics/metrics"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"log/slog"
	"os"
	"time"
)

const defaultHost = "victoria-metrics:8428"

var defaultTimeInterval = 10 * time.Second

var LastInstance string

// InitMetrics starts to push the metrics of the process to VictoriaMetrics, as instance. A service goes on
// when it cannot: it logs an ERROR record to stderr, as the module "victoriametricsinit", since nothing
// pushes its metrics then until it restarts.
func InitMetrics(instance string) {
	LastInstance = instance
	host := os.Getenv("VICTORIA_METRICS_HOST")
	if host == "" {
		host = defaultHost
	}

	timeInterval, err := time.ParseDuration(os.Getenv("VICTORIA_METRICS_INTERVAL"))
	if err != nil || timeInterval <= 0 {
		timeInterval = defaultTimeInterval
	}

	err = metrics.InitPush(
		fmt.Sprintf("http://%s/api/v1/import/prometheus", host),
		timeInterval,
		fmt.Sprintf(`instance="%s"`, instance),
		true,
	)

	if err != nil {
		// it is not given the logger of the service: a logger of its own, of all the levels
		log := logging.New(os.Stderr, slog.LevelDebug).With("module", "victoriametricsinit")
		log.Error("metrics push not started", "error", err)
	}
}
