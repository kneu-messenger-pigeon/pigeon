package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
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

func TestQrCodePathTooLong(t *testing.T) {
	// a QR code holds 2331 bytes at most at level M
	_, _, err := qrCodePath(strings.Repeat("a", 2400))
	assert.Error(t, err)
}

func TestConfirmLoginPageWithoutQrCode(t *testing.T) {
	out := &bytes.Buffer{}
	controller := &ApiController{log: logging.NewWithoutTime(out)}
	router := controller.setupRouter()

	// a deep link too long for a QR code: isConfirmRedirectUri lets other parameters through
	redirectUri := testBotDeepLink + "&padding=" + strings.Repeat("a", 2400)
	router.GET("/test-confirm", func(c *gin.Context) {
		controller.confirmLoginPage(c, authorizerapi.AuthOptionsClaims{RedirectUri: redirectUri}, events.NewConfirmationCode())
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/test-confirm", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `<a class="button" href="https://t.me/test_bot?padding=`)
	assert.NotContains(t, w.Body.String(), "<svg")
	assert.Equal(t, `{"level":"WARN","msg":"qr code not drawn","error":"text too long to encode as QR"}`+"\n", out.String())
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
