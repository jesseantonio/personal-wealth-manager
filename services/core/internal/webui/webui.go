// Package webui serve o painel: o front de web/, compilado e embutido no
// binário do Core. Não há servidor de front separado (ADR-017).
//
// A pasta dist deste pacote tem só uma página de aviso. Na imagem Docker, o
// resultado de "npm run build" é copiado por cima dela antes de o Go compilar.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
)

//go:embed all:dist
var embedded embed.FS

// Handler serve os arquivos do painel. Um caminho que não é um arquivo é uma
// tela do front (/ordens, /carteira): recebe o index.html, e quem escolhe a
// tela é o roteador do navegador.
func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // a pasta é embutida na compilação: não acontece
	}
	return handler(dist)
}

func handler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Uma rota de API que não existe é um erro da API, e não uma tela.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			svc.WriteError(w, http.StatusNotFound, "rota não encontrada")
			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if info, err := fs.Stat(dist, name); err == nil && !info.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				// O nome desses arquivos leva o hash do conteúdo: nunca mudam.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		// Um arquivo de assets/ que não existe é de uma versão antiga do painel:
		// responder com o index.html faria o navegador tentar rodá-lo como script.
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}

		// O index.html aponta para os arquivos da versão atual: é sempre conferido.
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, dist, "index.html")
	})
}
