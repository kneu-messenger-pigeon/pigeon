// Package supervisor runs the components of a service, which were services of their own before,
// in one process. The service gives each component its logger, with the name of the component as
// its "component" attribute.
package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Component is one of the former services, run until ctx is done.
type Component struct {
	Name string
	Run  func(ctx context.Context) error
}

// ErrStopped is the error of a component that returned nil while ctx was not done.
var ErrStopped = errors.New("stopped unexpectedly")

// shutdownTimeout bounds the wait for the components once one has stopped or a signal came:
// one stuck in work that does not watch ctx must not keep the process from exiting.
var shutdownTimeout = 30 * time.Second

// Run runs the components together. The first to return while ctx is not done
// stops the others, and its error is returned: the process exits and Docker restarts it,
// as it restarted each former service. When ctx is done, nil is returned.
//
// It logs to log, as the module "supervisor", the error of a component that stops after ctx is done, and
// the components that are still running when it gives up waiting for them.
func Run(ctx context.Context, log *slog.Logger, components []Component) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	log = log.With("module", "supervisor")

	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(components))
	for _, c := range components {
		go func() { results <- result{c.Name, c.Run(ctx)} }()
	}

	var failure error
	done := ctx.Done()
	var deadline <-chan time.Time
	for remaining := len(components); remaining > 0; {
		select {
		case r := <-results:
			remaining--
			if ctx.Err() == nil {
				failure = fmt.Errorf("%s: %w", r.name, cmp.Or(r.err, ErrStopped))
				cancel()
			} else if r.err != nil && !errors.Is(r.err, context.Canceled) {
				log.Error("component stopped with an error", "component", r.name, "error", r.err)
			}
		case <-done:
			done, deadline = nil, time.After(shutdownTimeout)
		case <-deadline:
			log.Error("components still running, exit anyway", "remaining", remaining, "waited", shutdownTimeout.String())
			return failure
		}
	}
	return failure
}
