package ledger

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jesseantonio/personal-wealth-manager/contracts/messages"
)

// ImportRequest é o corpo de POST /api/accounts/{id}/imports.
type ImportRequest struct {
	// Content é o texto do extrato OFX, já em UTF-8 (o painel converte os
	// arquivos em windows-1252, comuns nos bancos brasileiros).
	Content string `json:"content"`
	// FileName é o nome do arquivo, só para o log. Opcional.
	FileName string `json:"fileName,omitempty"`
}

// ImportResult é o que a importação fez.
type ImportResult struct {
	ImportID uuid.UUID `json:"importId"`
	// Imported são os lançamentos novos; Duplicates, os que já estavam na
	// conta (o mesmo extrato importado de novo); Skipped, os de valor zero.
	Imported   int `json:"imported"`
	Duplicates int `json:"duplicates"`
	Skipped    int `json:"skipped"`
	// Transactions são os lançamentos novos, na ordem em que entraram.
	Transactions []Transaction `json:"transactions"`
	// Available é o saldo da conta depois da importação.
	Available      string `json:"available"`
	AccountVersion int64  `json:"accountVersion"`
	// BankBalance é o saldo final que o banco informa no extrato, se houver:
	// comparado com Available, mostra se a conta bate com o banco.
	BankBalance *string `json:"bankBalance,omitempty"`
}

// ImportStatement importa um extrato OFX na conta. Cada transação nova vira
// um lançamento, como se tivesse sido lançada pela API: muda o saldo pelo
// UPDATE condicional e publica balance.updated e transaction.recorded.
//
// É idempotente: a transação guarda o id que o banco deu a ela (FITID), e
// importar o mesmo extrato de novo, ou um período que se sobrepõe, não
// duplica nada (o mesmo princípio da inbox, R1).
//
// Ou tudo entra, ou nada: se um gasto deixaria a conta sem saldo, a
// importação inteira é recusada (409), e nenhum lançamento fica pela metade.
func (s *Service) ImportStatement(ctx context.Context, accountID uuid.UUID, req ImportRequest) (ImportResult, error) {
	statement, err := parseOFX(req.Content)
	if err != nil {
		return ImportResult{}, err
	}
	importID, err := uuid.NewV7()
	if err != nil {
		return ImportResult{}, err
	}
	result := ImportResult{ImportID: importID, Transactions: []Transaction{}}

	// Na ordem do extrato: por data, e no mesmo dia as entradas antes das
	// saídas. Assim um gasto pago com um crédito do mesmo dia cabe no saldo.
	entries := slices.Clone(statement.Entries)
	slices.SortStableFunc(entries, func(a, b ofxEntry) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), -a.Amount.Cmp(b.Amount))
	})

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A trava da conta vale para a importação inteira: duas importações do
		// mesmo extrato ao mesmo tempo são feitas uma depois da outra, e a
		// segunda já enxerga o que a primeira gravou.
		if err := lockAccount(ctx, tx, accountID, trackTransactions); err != nil {
			return err
		}
		for _, e := range entries {
			if e.Amount.IsZero() {
				result.Skipped++
				continue
			}
			var exists bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS (SELECT 1 FROM cash_transaction WHERE account_id = $1 AND external_id = $2)`,
				accountID, e.ID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				result.Duplicates++
				continue
			}
			if err := checkDate("data do extrato", e.Date, true); err != nil {
				return err
			}
			id, err := uuid.NewV7()
			if err != nil {
				return err
			}
			kind := kindIncome
			if e.Amount.IsNegative() {
				kind = kindExpense
			}
			category := categorize(kind, e.Description)
			externalID := e.ID
			t := Transaction{
				ID: id, AccountID: accountID, Kind: kind, Amount: e.Amount.Abs().StringFixed(2),
				Category: &category, Description: e.Description, OccurredOn: e.Date, ExternalID: &externalID,
			}
			if err := s.post(ctx, tx, &t, messages.BalanceUpdatedV1ReasonTransaction, importID.String()); err != nil {
				if errors.Is(err, ErrInsufficient) {
					return fmt.Errorf("%w: o gasto de %s (R$ %s, %q) deixaria a conta sem saldo; "+
						"confira o saldo da conta antes do primeiro dia do extrato e importe de novo",
						ErrInsufficient, e.Date, t.Amount, e.Description)
				}
				return err
			}
			result.Transactions = append(result.Transactions, t)
		}
		result.Imported = len(result.Transactions)
		return tx.QueryRow(ctx, `SELECT available::text, version FROM cash_balance WHERE account_id = $1`, accountID).
			Scan(&result.Available, &result.AccountVersion)
	})
	if err != nil {
		return ImportResult{}, err
	}
	if statement.Balance != nil {
		bank := statement.Balance.StringFixed(2)
		result.BankBalance = &bank
	}
	s.log.Info("extrato importado", "correlationId", importID, "accountId", accountID, "file", req.FileName,
		"imported", result.Imported, "duplicates", result.Duplicates, "skipped", result.Skipped)
	return result, nil
}
