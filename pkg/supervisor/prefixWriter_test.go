package supervisor

import (
	"bytes"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"strings"
	"sync"
	"testing"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestPrefixWriter(t *testing.T) {
	t.Run("lines", func(t *testing.T) {
		var out bytes.Buffer
		shared := NewOutput(&out)
		a := shared.Prefixed("a")
		b := shared.Prefixed("b")

		n, err := a.Write([]byte("one\ntwo"))
		assert.NoError(t, err)
		assert.Equal(t, 7, n)
		_, _ = a.Write([]byte(" more\n"))
		_, _ = b.Write([]byte("x\n"))
		n, err = b.Write(nil)
		assert.NoError(t, err)
		assert.Zero(t, n)

		assert.Equal(t, "[a] one\n[a] two more\n[b] x\n", out.String())
	})

	t.Run("unfinished line of another writer", func(t *testing.T) {
		var out bytes.Buffer
		shared := NewOutput(&out)
		a := shared.Prefixed("a")
		b := shared.Prefixed("b")

		_, _ = a.Write([]byte("Start import: "))
		_, _ = a.Write([]byte("."))
		_, _ = b.Write([]byte("Receive event\n"))
		_, _ = a.Write([]byte(". finished\n"))
		_, _ = b.Write([]byte("done\n"))

		assert.Equal(t, "[a] Start import: .\n[b] Receive event\n[a] . finished\n[b] done\n", out.String())
	})

	t.Run("concurrent writers", func(t *testing.T) {
		var out bytes.Buffer
		shared := NewOutput(&out)
		a := shared.Prefixed("a")
		b := shared.Prefixed("b")

		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			wg.Add(2)
			go func() { defer wg.Done(); _, _ = a.Write([]byte("line\n")) }()
			go func() { defer wg.Done(); _, _ = b.Write([]byte("line\n")) }()
		}
		wg.Wait()

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		assert.Len(t, lines, 100)
		for _, line := range lines {
			assert.Regexp(t, `^\[[ab]\] line$`, line)
		}
	})

	t.Run("error of the output", func(t *testing.T) {
		n, err := NewOutput(failWriter{}).Prefixed("c").Write([]byte("z"))

		assert.EqualError(t, err, "closed")
		assert.Zero(t, n)
	})

	t.Run("logger of a component", func(t *testing.T) {
		var out bytes.Buffer
		shared := NewOutput(&out)
		a := shared.Prefixed("a")
		b := shared.Prefixed("b")

		_, _ = a.Write([]byte("Start import: ."))
		logging.FromWriter(b).Warn("retry", "attempt", 2)
		logging.FromWriter(a).Info("imported")
		_, _ = a.Write([]byte(". finished\n"))

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		assert.Len(t, lines, 4)
		assert.Equal(t, "[a] Start import: .", lines[0])
		// a JSON line of its own, with no prefix, that names the component
		assert.Regexp(t, `^\{"time":"[^"]+","level":"WARN","msg":"retry","component":"b","attempt":2\}$`, lines[1])
		assert.Regexp(t, `^\{"time":"[^"]+","level":"INFO","msg":"imported","component":"a"\}$`, lines[2])
		assert.Equal(t, "[a] . finished", lines[3])
	})
}
