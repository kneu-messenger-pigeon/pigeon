package ginrecovery

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
)

func TestNew(t *testing.T) {
	// gin.Recovery() would print the panic there
	ginErrors := &bytes.Buffer{}
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = ginErrors
	t.Cleanup(func() { gin.DefaultErrorWriter = previousErrorWriter })

	out := &bytes.Buffer{}
	router := gin.New()
	router.Use(New(logging.NewWithoutTime(out)))
	router.GET("/panic", func(*gin.Context) {
		panic("boom")
	})
	router.POST("/panic-error", func(*gin.Context) {
		panic(errors.New("bang"))
	})
	router.GET("/ok", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	serve := func(method string, target string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req, _ := http.NewRequest(method, target, nil)
		router.ServeHTTP(w, req)
		return w
	}

	t.Run("a panic is answered 500 and is an ERROR record", func(t *testing.T) {
		out.Reset()
		ginErrors.Reset()

		w := serve(http.MethodGet, "/panic?state=secret")

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Empty(t, w.Body.String())
		assert.Regexp(t,
			`^\{"level":"ERROR","msg":"request panicked","method":"GET","path":"/panic","error":"boom",`+
				`"stack":"goroutine [^"]+TestNew[^"]+"\}\n$`,
			out.String(),
		)
		assert.NotContains(t, out.String(), "secret", "the query, with the state of a login, is not written")
		assert.Empty(t, ginErrors.String())
	})

	t.Run("a panic with an error writes its message", func(t *testing.T) {
		out.Reset()
		ginErrors.Reset()

		w := serve(http.MethodPost, "/panic-error")

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Regexp(t,
			`^\{"level":"ERROR","msg":"request panicked","method":"POST","path":"/panic-error","error":"bang","stack":"[^"]+"\}\n$`,
			out.String(),
		)
		assert.Empty(t, ginErrors.String())
	})

	t.Run("a request that does not panic writes no record", func(t *testing.T) {
		out.Reset()
		ginErrors.Reset()

		w := serve(http.MethodGet, "/ok")

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "ok", w.Body.String())
		assert.Empty(t, out.String())
		assert.Empty(t, ginErrors.String())
	})
}
