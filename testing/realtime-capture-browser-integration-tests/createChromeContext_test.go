package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCdpSummaryLogger(t *testing.T) {
	var logged []string
	logger := cdpSummaryLogger(func(format string, v ...any) {
		logged = append(logged, fmt.Sprintf(format, v...))
	})

	logger("-> %s", []byte(`{"id":12,"sessionId":"S1","method":"Input.dispatchKeyEvent","params":{"type":"keyDown","text":"p"}}`))
	logger("<- %s", []byte(`{"id":12,"sessionId":"S1","result":{}}`))
	logger("<- %s", []byte(`{"method":"Network.requestWillBeSent","params":{"request":{"url":"https://dekanat.test/?sesID=SECRET"}}}`))
	logger("<- %s", []byte(`{"id":13,"error":{"code":-32000,"message":"Node not found"}}`))
	logger("received close frame")

	assert.Equal(t, []string{
		`-> "id":12 "method":"Input.dispatchKeyEvent"`,
		`<- "id":12`,
		`<- "method":"Network.requestWillBeSent"`,
		`<- "id":13 error`,
		"received close frame",
	}, logged)

	all := strings.Join(logged, "\n")
	assert.NotContains(t, all, `"text"`)
	assert.NotContains(t, all, "SECRET")
	assert.NotContains(t, all, "Node not found")
}
