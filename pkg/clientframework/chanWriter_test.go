package clientframework

import (
	"testing"
	"time"
)

// asyncWaitTimeout only bounds how long a test waits for an asynchronous call that never happens
// (a failing test); a passing test continues as soon as the call is made.
const asyncWaitTimeout = time.Second * 10

// chanWriter is the io.Writer of the logger for tests of handlers that log from a goroutine they start
// themselves. Every Write (the logger writes each record in exactly one) is passed to the test through a
// channel, so receiving it both waits for the handler goroutine and synchronizes with it. Reading a shared
// bytes.Buffer after a sleep does neither: it is a data race, and the write may not have happened yet on a
// loaded machine.
type chanWriter chan string

func newChanWriter() chanWriter {
	return make(chanWriter, 16)
}

func (w chanWriter) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}

// next waits for the next Write and returns the written text.
func (w chanWriter) next(t *testing.T) string {
	t.Helper()
	select {
	case s := <-w:
		return s
	case <-time.After(asyncWaitTimeout):
		t.Fatal("timed out waiting for output")
		return ""
	}
}

// waitClosed waits until the code under test closes done (e.g. from a mock's Run func).
func waitClosed(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(asyncWaitTimeout):
		t.Fatal("timed out waiting for the handler goroutine")
	}
}
