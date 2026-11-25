// Package upstream repassa ao Analytics e ao assistente as rotas que são
// deles: /api/analytics/* e /api/assistant/*.
//
// São as únicas chamadas HTTP do Core a outro serviço, e existem só para o
// front ter uma origem só. O Core não lê a resposta nem depende dela: com o
// outro serviço fora do ar, estas rotas respondem 502 e o resto da API segue.
package upstream

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/tracing"
)

// dialTimeout é o prazo para abrir a conexão: um serviço fora do ar é
// percebido logo.
const dialTimeout = 2 * time.Second

// Target é um serviço para onde o Core repassa requisições.
type Target struct {
	// Name aparece no log ("o Analytics não respondeu").
	Name string
	// URL vem da variável Env (ANALYTICS_URL, ASSISTANT_URL).
	URL, Env string
	// Timeout é quanto esperar pela resposta. Sem prazo, um serviço travado
	// prenderia as requisições do front.
	Timeout time.Duration
	// Unavailable é a mensagem de erro (502) para a tela.
	Unavailable string
}

// New devolve o handler que repassa a requisição, com o mesmo caminho, para
// o serviço do alvo.
func New(t Target, log *slog.Logger) (http.Handler, error) {
	target, err := url.Parse(t.URL)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, fmt.Errorf("config: %s deve ser um endereço http(s), como http://servico:8080", t.Env)
	}
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// O trace da requisição continua do outro lado.
			tracing.InjectHTTP(r.In.Context(), r.Out.Header)
		},
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
			ResponseHeaderTimeout: t.Timeout,
			MaxIdleConns:          4,
			IdleConnTimeout:       time.Minute,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			// Quem desistiu foi o cliente (trocou de tela): não há a quem
			// responder, e o outro serviço não tem culpa.
			if r.Context().Err() != nil {
				return
			}
			log.Warn(t.Name+" não respondeu", "path", r.URL.Path, "error", err)
			svc.WriteError(w, http.StatusBadGateway, t.Unavailable)
		},
	}, nil
}
