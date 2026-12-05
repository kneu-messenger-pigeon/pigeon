package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Dekanat is behind Cloudflare, which compresses the response with what the client accepts.
// The proxy must still rewrite the body, so it has to get it decompressed.
func TestReverseProxyRewritesCompressedBody(t *testing.T) {
	const prodScript = "https://example.com/prod/capture.js"
	const testScript = "https://example.com/integration-testing/capture.js"

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `var script = "` + prodScript + `";`
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			_, _ = io.WriteString(w, body)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = io.WriteString(gz, body)
		_ = gz.Close()
	}))
	defer remote.Close()

	replacer := NewCaptureScriptUrlReplacer(prodScript, testScript)
	proxy := NewReverseProxy(remote.URL, replacer.Replace)
	proxyUrl, _ := url.Parse(proxy.ProxyOrigin)

	request, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+proxyUrl.Port()+"/js/js.js", nil)
	request.Header.Set("Accept-Encoding", "gzip, deflate, br, zstd") // as Chrome sends it

	var response *http.Response
	var err error
	for attempt := 0; attempt < 50; attempt++ { // the proxy starts listening in a goroutine
		response, err = http.DefaultClient.Do(request)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !assert.NoError(t, err) {
		return
	}
	defer response.Body.Close()

	body, _ := io.ReadAll(response.Body)
	assert.Empty(t, response.Header.Get("Content-Encoding"))
	assert.Equal(t, `var script = "`+testScript+`";`, string(body))
	assert.Equal(t, 1, replacer.GetReplacedPageCount())
}
