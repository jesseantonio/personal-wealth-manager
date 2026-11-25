// Package ledger é a parte de patrimônio do Core: contas, lançamentos de
// gastos e receitas, transferências, saldos informados (FGTS) e assinaturas.
//
// Toda mudança de saldo passa pelo pacote balance, que faz as três coisas que
// não podem se separar, como na saga das ordens:
//   - o saldo só diminui por um UPDATE condicional, nunca por "ler, decidir e
//     gravar" (o cartão de crédito vai até o limite; as outras contas, até zero);
//   - a versão da conta sobe a cada mudança e viaja nas mensagens;
//   - a mudança e as mensagens que a contam (balance.updated e, num
//     lançamento, transaction.recorded) são gravadas na mesma transação, pela
//     outbox.
package ledger

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/envelope"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/money"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
)

// Os erros que a API traduz em resposta (svc.Fail).
var (
	// ErrInvalid indica um pedido que não passa na validação.
	ErrInvalid = svc.ErrInvalid
	// ErrNotFound indica uma conta ou uma assinatura que não existe.
	ErrNotFound = svc.ErrNotFound
	// ErrInsufficient indica que a conta não tem saldo (ou limite) para o
	// lançamento. Nada foi alterado.
	ErrInsufficient = fmt.Errorf("%w: saldo insuficiente", svc.ErrConflict)
)

// Como a conta é acompanhada.
const (
	// trackTransactions: a conta tem extrato, e o saldo é a soma dele.
	trackTransactions = "transactions"
	// trackSnapshot: só o saldo é informado, de tempos em tempos (FGTS).
	trackSnapshot = "balance_snapshot"
	// trackLoan: financiamento. O saldo é o saldo devedor informado, negativo.
	trackLoan = "loan"
)

// Limites dos textos livres. São os mesmos dos contratos das mensagens
// (contracts_test.go confere), para um texto grande demais ser recusado aqui,
// com 422, e não ao montar o evento.
const (
	maxName        = 120
	maxCategory    = 60
	maxDescription = 200
)

const dateLayout = "2006-01-02"

// Service implementa o patrimônio.
type Service struct {
	pool *pgxpool.Pool
	reg  *envelope.Registry
	log  *slog.Logger
}

// New cria o serviço.
func New(pool *pgxpool.Pool, reg *envelope.Registry, log *slog.Logger) *Service {
	return &Service{pool: pool, reg: reg, log: log}
}

// parseID lê um UUID que veio no corpo do pedido.
func parseID(field, value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %s deve ser um UUID", ErrInvalid, field)
	}
	return id, nil
}

// parseAmount lê um valor em reais maior que zero, como texto ("59.90").
func parseAmount(field, value string) (decimal.Decimal, error) {
	amount, err := money.Amount(value)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%w: %s: %w", ErrInvalid, field, err)
	}
	return amount, nil
}

// checkDate confere uma data de negócio ("2026-11-16"). Com allowFuture
// falso, recusa uma data futura; a folga de um dia cobre o fuso: o relógio do
// serviço está em UTC, e o usuário pode estar num dia à frente dele.
func checkDate(field, value string, allowFuture bool) error {
	day, err := time.Parse(dateLayout, value)
	if err != nil {
		return fmt.Errorf("%w: %s deve ser uma data no formato AAAA-MM-DD", ErrInvalid, field)
	}
	if !allowFuture && day.After(time.Now().UTC().AddDate(0, 0, 1)) {
		return fmt.Errorf("%w: %s não pode ser uma data futura", ErrInvalid, field)
	}
	return nil
}

// parseText tira os espaços das pontas e confere o tamanho de um texto livre.
func parseText(field, value string, maxLen int, required bool) (string, error) {
	value = strings.TrimSpace(value)
	if required && value == "" {
		return "", fmt.Errorf("%w: informe %s", ErrInvalid, field)
	}
	if utf8.RuneCountInString(value) > maxLen {
		return "", fmt.Errorf("%w: %s tem no máximo %d caracteres", ErrInvalid, field, maxLen)
	}
	return value, nil
}
