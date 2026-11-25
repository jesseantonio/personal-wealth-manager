package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
)

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec
}

func TestHandlerServesTheFrontAndItsRoutes(t *testing.T) {
	h := handler(fstest.MapFS{
		"index.html":          {Data: []byte("<html>painel</html>")},
		"assets/index-abc.js": {Data: []byte("console.log(1)")},
	})

	for _, screen := range []string{"/", "/ordens", "/carteira", "/gastos", "/uma/tela/que/nao/existe"} {
		rec := get(t, h, screen)
		assert.Equal(t, http.StatusOK, rec.Code, screen)
		assert.Contains(t, rec.Body.String(), "painel", "%s recebe o index.html: quem escolhe a tela é o navegador", screen)
		assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), screen)
	}

	asset := get(t, h, "/assets/index-abc.js")
	assert.Equal(t, http.StatusOK, asset.Code)
	assert.Equal(t, "console.log(1)", asset.Body.String())
	assert.Contains(t, asset.Header().Get("Cache-Control"), "immutable")
	assert.Contains(t, asset.Header().Get("Content-Type"), "javascript")
}

func TestMissingAssetIsNotAScreen(t *testing.T) {
	h := handler(fstest.MapFS{"index.html": {Data: []byte("<html>painel</html>")}})

	rec := get(t, h, "/assets/index-de-uma-versao-antiga.js")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), "painel")
}

func TestUnknownAPIRouteIsAnAPIErrorAndNotAScreen(t *testing.T) {
	h := handler(fstest.MapFS{"index.html": {Data: []byte("<html>painel</html>")}})

	rec := get(t, h, "/api/nada")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.JSONEq(t, `{"error": "rota não encontrada"}`, rec.Body.String())
}

func TestEmbeddedDistHasAnIndex(t *testing.T) {
	rec := get(t, Handler(), "/")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
}
