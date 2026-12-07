// Package supervisor runs the components of a service, which were services of their own before,
// in one process, and starts each line they write with the name of its component.
package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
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
func Run(ctx context.Context, out io.Writer, components []Component) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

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
				_, _ = fmt.Fprintf(out, "%s stopped: %v\n", r.name, r.err)
			}
		case <-done:
			done, deadline = nil, time.After(shutdownTimeout)
		case <-deadline:
			_, _ = fmt.Fprintf(out, "%d component(s) still running after %s: exit anyway\n", remaining, shutdownTimeout)
			return failure
		}
	}
	return failure
}
