package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/VictoriaMetrics/fastcache"
	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/authorizerapi"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"rsc.io/qr"
)

// confirmLoginPage shows the student, who has just logged in at KNEU, the deep link of the bot with the
// confirmation code of the login: a button for the device that has Telegram, and the QR code of the link for
// a phone, when the login was made on a computer. The client binds the login only when the bot gets the code
// from the chat that asked for it (see events.UserAuthorizedEvent).
//
// A redirect straight to the deep link left the student on a t.me page when the browser did not open
// Telegram, with nothing to say that a step was left. The page has no script: t.me already tries to open the
// app with tg:// on load, and a browser without the app would show an error instead of this page.
func (controller *ApiController) confirmLoginPage(c *gin.Context, claims authorizerapi.AuthOptionsClaims, confirmationCode string) {
	// parseState accepts only a state whose redirect URI passes isConfirmRedirectUri, so it parses
	deepLink, _ := url.Parse(claims.RedirectUri)
	query := deepLink.Query()
	query.Set("start", confirmationCode)
	deepLink.RawQuery = query.Encode()

	qrSize, qrPath, err := qrCodePath(deepLink.String())
	if err != nil {
		// the button is enough on the device that has Telegram
		_, _ = fmt.Fprintf(controller.out, "Failed to draw the QR code of the confirmation link: %v\n", err)
	}

	nonce := newNonce()
	// the code is for this browser only: neither kept by a cache nor sent to t.me as the referrer
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+nonce+"'; "+
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'")

	c.HTML(http.StatusOK, "confirm.html", gin.H{
		"deepLink": deepLink.String(),
		"qrSize":   qrSize,
		"qrPath":   qrPath,
		"nonce":    nonce,
	})
}

// qrQuietZone is the white margin around a QR code, in modules, that the standard asks for.
const qrQuietZone = 4

// qrCodePath draws the QR code of text as the path of its dark modules, one rectangle per run of them in a
// row, in a square of size modules that includes the quiet zone.
func qrCodePath(text string) (size int, path string, err error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return 0, "", err
	}

	var builder strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			start := x
			for x+1 < code.Size && code.Black(x+1, y) {
				x++
			}
			width := x - start + 1
			_, _ = fmt.Fprintf(&builder, "M%d %dh%dv1h-%dz", start+qrQuietZone, y+qrQuietZone, width, width)
		}
	}

	return code.Size + 2*qrQuietZone, builder.String(), nil
}

// newNonce makes the CSP nonce of a page: 128 random bits.
func newNonce() string {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce) // never fails, see crypto/rand.Read
	return base64.RawURLEncoding.EncodeToString(nonce)
}

// shownLoginCache keeps the confirmation code that the page of a login showed, by the request to /complete
// (its state and KNEU code), so that a reload of the page shows it again: the KNEU code of the request is
// spent, so the login cannot be made again. A phone reloads a tab that its browser unloaded while the student
// was in Telegram.
type shownLoginCache struct {
	cache *fastcache.Cache
}

func newShownLoginCache() *shownLoginCache {
	// fastcache takes 32 MB at least, but allocates them as it fills: a login takes less than 1 KB
	return &shownLoginCache{cache: fastcache.New(1)}
}

func shownLoginKey(state string, kneuCode string) []byte {
	return []byte(state + "\x00" + kneuCode)
}

// Set keeps the confirmation code shown at shownAt for the request.
func (cache *shownLoginCache) Set(state string, kneuCode string, confirmationCode string, shownAt time.Time) {
	value := binary.BigEndian.AppendUint64(nil, uint64(shownAt.Unix()))
	cache.cache.Set(shownLoginKey(state, kneuCode), append(value, confirmationCode...))
}

// Get tells whether a page was shown for the request, and returns its confirmation code, or "" once its login
// no longer waits for it (events.ConfirmationCodeLifetime).
func (cache *shownLoginCache) Get(state string, kneuCode string, now time.Time) (confirmationCode string, shown bool) {
	value, shown := cache.cache.HasGet(nil, shownLoginKey(state, kneuCode))
	if !shown || len(value) < 8 {
		return "", false
	}

	shownAt := time.Unix(int64(binary.BigEndian.Uint64(value)), 0)
	if now.Sub(shownAt) >= events.ConfirmationCodeLifetime {
		return "", true
	}
	return string(value[8:]), true
}
