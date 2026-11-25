package svc

import (
	"errors"
	"log/slog"
	"net/http"
)

// Os erros que uma operação da API devolve para dizer por que o pedido não
// foi atendido. Fail os traduz no status HTTP. Embrulhe com %w para dar o
// detalhe: fmt.Errorf("%w: amount deve ser maior que zero", svc.ErrInvalid).
var (
	// ErrInvalid: o pedido não passa na validação (422).
	ErrInvalid = errors.New("pedido inválido")
	// ErrNotFound: o recurso do caminho não existe (404).
	ErrNotFound = errors.New("não encontrado")
	// ErrConflict: o pedido é válido, mas o estado atual não o permite, como
	// um gasto sem saldo (409). Nada foi alterado.
	ErrConflict = errors.New("recusado")
)

// Fail responde com o status que corresponde ao erro de uma operação. Um erro
// que não é nenhum dos acima é defeito ou dependência fora do ar: vai para o
// log, com a rota, e a resposta é 500 sem detalhes.
func Fail(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		WriteError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, ErrNotFound):
		WriteError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrConflict):
		WriteError(w, http.StatusConflict, err.Error())
	default:
		log.Error("a requisição falhou", "route", r.Pattern, "error", err)
		WriteError(w, http.StatusInternalServerError, "erro interno")
	}
}
