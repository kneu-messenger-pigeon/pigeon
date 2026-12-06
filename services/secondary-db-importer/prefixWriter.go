package main

import (
	"bytes"
	"io"
	"sync"
)

// sharedOutput is the process's stdout, shared by the components. The mutex keeps each
// Write whole; open is the writer whose last line is not finished (progress dots).
type sharedOutput struct {
	mu   sync.Mutex
	out  io.Writer
	open *prefixWriter
}

// prefixWriter starts each line a component writes with its name.
type prefixWriter struct {
	shared *sharedOutput
	prefix []byte
}

func newPrefixWriter(shared *sharedOutput, name string) *prefixWriter {
	return &prefixWriter{shared: shared, prefix: []byte("[" + name + "] ")}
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
