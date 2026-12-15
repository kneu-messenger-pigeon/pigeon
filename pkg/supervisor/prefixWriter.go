package supervisor

import (
	"bytes"
	"io"
	"log/slog"
	"sync"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
)

// Output is the process's stdout, shared by the components. The mutex keeps each
// Write whole; open is the writer whose last line is not finished (progress dots).
type Output struct {
	mu   sync.Mutex
	out  io.Writer
	open *prefixWriter
}

// NewOutput shares out among the components.
func NewOutput(out io.Writer) *Output {
	return &Output{out: out}
}

// Logger returns a logger that writes JSON lines with no prefix, and ends an unfinished line of a component
// as the writers of Prefixed do: the logger of the service, for Run.
func (o *Output) Logger() *slog.Logger {
	return logging.New(&prefixWriter{shared: o}, slog.LevelDebug)
}

// Prefixed returns the writer of a component: it starts each line with "[name] ".
// Its Logger method gives the logger of the component, for logging.FromWriter.
func (o *Output) Prefixed(name string) io.Writer {
	return &prefixWriter{shared: o, name: name, prefix: []byte("[" + name + "] ")}
}

// prefixWriter starts each line a component writes with its name.
type prefixWriter struct {
	shared *Output
	name   string
	prefix []byte
}

// Logger returns the logger of the component: Output.Logger, with the name of the component as the
// "component" of its records.
func (w *prefixWriter) Logger() *slog.Logger {
	return w.shared.Logger().With("component", w.name)
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	s := w.shared
	s.mu.Lock()
	defer s.mu.Unlock()

	buf := make([]byte, 0, len(p)+len(w.prefix)+1)
	midLine := s.open == w
	if s.open != nil && !midLine {
		// the unfinished line of another component ends here, it goes on in a line of its own
		buf = append(buf, '\n')
	}
	for rest := p; len(rest) > 0; {
		if !midLine {
			buf = append(buf, w.prefix...)
		}
		line := rest
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			line = rest[:i+1]
		}
		buf = append(buf, line...)
		rest = rest[len(line):]
		midLine = line[len(line)-1] != '\n'
	}

	s.open = nil
	if midLine {
		s.open = w
	}
	if _, err := s.out.Write(buf); err != nil {
		return 0, err
	}
	return len(p), nil
}
