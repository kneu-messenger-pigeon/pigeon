package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/stretchr/testify/assert"
	"rsc.io/qr"
)

func TestQrCodePath(t *testing.T) {
	text := "https://t.me/test_bot?start=" + events.NewConfirmationCode()

	size, path, err := qrCodePath(text)
	assert.NoError(t, err)

	code, _ := qr.Encode(text, qr.M)
	assert.Equal(t, code.Size+2*qrQuietZone, size)

	// draw the path back: each rectangle is one run of dark modules in a row
	drawn := make([][]bool, size)
	for y := range drawn {
		drawn[y] = make([]bool, size)
	}
	for _, rectangle := range strings.Split(strings.TrimSuffix(path, "z"), "z") {
		var x, y, width, back int
		_, err := fmt.Sscanf(rectangle, "M%d %dh%dv1h-%d", &x, &y, &width, &back)
		if !assert.NoError(t, err, rectangle) || !assert.Equal(t, width, back, rectangle) {
			return
		}
		for i := 0; i < width; i++ {
			assert.False(t, drawn[y][x+i], "drawn twice: %d %d", x+i, y)
			drawn[y][x+i] = true
		}
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			expected := code.Black(x-qrQuietZone, y-qrQuietZone) // white outside the code: the quiet zone
			if drawn[y][x] != expected {
				t.Fatalf("module %d %d: drawn %v, expected %v", x, y, drawn[y][x], expected)
			}
		}
	}
}

func TestNewNonce(t *testing.T) {
	nonce := newNonce()
	assert.Regexp(t, `^[A-Za-z0-9_-]{22}$`, nonce)
	assert.NotEqual(t, nonce, newNonce())
}

func TestShownLoginCache(t *testing.T) {
	cache := newShownLoginCache()
	shownAt := time.Unix(1_800_000_000, 0)
	confirmationCode := events.NewConfirmationCode()

	code, shown := cache.Get("state", "kneu-code", shownAt)
	assert.False(t, shown)
	assert.Empty(t, code)

	cache.Set("state", "kneu-code", confirmationCode, shownAt)

	code, shown = cache.Get("state", "kneu-code", shownAt.Add(events.ConfirmationCodeLifetime-time.Second))
	assert.True(t, shown)
	assert.Equal(t, confirmationCode, code)

	// another KNEU code for the same state is another login: the student opened the login link again
	_, shown = cache.Get("state", "kneu-code-2", shownAt)
	assert.False(t, shown)
	_, shown = cache.Get("state\x00kneu", "code", shownAt)
	assert.False(t, shown)

	code, shown = cache.Get("state", "kneu-code", shownAt.Add(events.ConfirmationCodeLifetime))
	assert.True(t, shown)
	assert.Empty(t, code)
}
