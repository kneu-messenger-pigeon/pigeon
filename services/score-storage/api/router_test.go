package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
)

// the router recovers with pkg/ginrecovery, whose test covers the record
func TestSetupRouterRecovers(t *testing.T) {
	out := &bytes.Buffer{}
	router := setupRouter(logging.NewWithoutTime(out), NewMockStorageInterface(t))
	router.GET("/panic/:student_id", func(*gin.Context) {
		panic("boom")
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodGet, "/panic/23", nil)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Regexp(t,
		`^\{"level":"ERROR","msg":"request panicked","method":"GET","path":"/panic/23","error":"boom","stack":"[^"]+"\}\n$`,
		out.String(),
	)
}
