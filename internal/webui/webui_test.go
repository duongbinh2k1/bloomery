package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestHandler(t *testing.T) {
	ui := handler(fstest.MapFS{
		"index.html":      {Data: []byte("<html>app</html>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
		".gitkeep":        {Data: nil},
	})
	get := func(method, p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ui.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, p, nil))
		return rec
	}

	rec := get(http.MethodGet, "/runs/42")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "app", "client routes get index.html")
	require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	require.Equal(t, CSP, rec.Header().Get("Content-Security-Policy"))
	require.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))

	rec = get(http.MethodGet, "/assets/app-1.js")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Cache-Control"), "immutable")

	require.Equal(t, http.StatusNotFound, get(http.MethodGet, "/assets/missing.js").Code)
	require.Equal(t, http.StatusNotFound, get(http.MethodGet, "/favicon.ico").Code)
	require.Equal(t, http.StatusNotFound, get(http.MethodGet, "/.gitkeep").Code, "dot files are not served")
	require.Contains(t, get(http.MethodGet, "/../../etc/passwd").Body.String(), "app", "paths stay inside the UI")
	require.Equal(t, http.StatusMethodNotAllowed, get(http.MethodPost, "/runs").Code)
}

func TestHandlerNotBuilt(t *testing.T) {
	rec := httptest.NewRecorder()
	handler(fstest.MapFS{".gitkeep": {}}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "make web")
}
