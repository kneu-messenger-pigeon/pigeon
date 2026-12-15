package logging

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewErrorLog(t *testing.T) {
	out := &bytes.Buffer{}
	errorLog := NewErrorLog(NewWithoutTime(out).With("component", "api"), "http server error")

	errorLog.Printf("http: Accept error: %s; retrying in 5ms", "accept tcp: too many open files")
	errorLog.Print("http: panic serving 127.0.0.1:1234: boom\ngoroutine 7 [running]:\nmain.handler()\n")
	errorLog.Print("http: superfluous response.WriteHeader call from main.handler (main.go:12)\n")

	assert.Equal(t,
		// WARN for a failed accept, which the server retries
		`{"level":"WARN","msg":"http server error","component":"api","error":"http: Accept error: accept tcp: too many open files; retrying in 5ms"}`+"\n"+
			// one record for a message of several lines
			`{"level":"ERROR","msg":"http server error","component":"api","error":"http: panic serving 127.0.0.1:1234: boom\ngoroutine 7 [running]:\nmain.handler()"}`+"\n"+
			`{"level":"ERROR","msg":"http server error","component":"api","error":"http: superfluous response.WriteHeader call from main.handler (main.go:12)"}`+"\n",
		out.String(),
	)
}
