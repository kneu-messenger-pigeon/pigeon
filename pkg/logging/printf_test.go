package logging

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrintfLogger(t *testing.T) {
	out := &bytes.Buffer{}
	logger := NewPrintfLogger(NewWithoutTime(out), "go-redis")

	logger.Printf(
		context.Background(), "redis: connection pool: failed to dial after %d attempts: %v",
		5, errors.New("dial tcp 127.0.0.1:6379: connect: connection refused"),
	)
	logger.Printf(context.Background(), "Conn has unread data, removing it\n")

	assert.Equal(
		t,
		`{"level":"WARN","msg":"go-redis","module":"go-redis",`+
			`"text":"redis: connection pool: failed to dial after 5 attempts: dial tcp 127.0.0.1:6379: connect: connection refused"}`+"\n"+
			`{"level":"WARN","msg":"go-redis","module":"go-redis","text":"Conn has unread data, removing it"}`+"\n",
		out.String(),
	)
}
