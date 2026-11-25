package ledger

import (
	"net/http"
	"strconv"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
)

// Routes registra a API de patrimônio. Ao contrário das ordens, estas rotas
// são síncronas: a mudança é só do Core, e a resposta já leva o resultado. O
// que chega depois, por evento, são os resumos do Analytics.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/accounts", s.handleCreateAccount)
	mux.HandleFunc("GET /api/accounts", s.handleListAccounts)
	mux.HandleFunc("GET /api/accounts/{id}", s.handleGetAccount)
	mux.HandleFunc("POST /api/accounts/{id}/transactions", s.handleRecordTransaction)
	mux.HandleFunc("GET /api/accounts/{id}/transactions", s.handleListTransactions)
	mux.HandleFunc("POST /api/accounts/{id}/snapshots", s.handleRecordSnapshot)
	mux.HandleFunc("GET /api/accounts/{id}/snapshots", s.handleListSnapshots)
	mux.HandleFunc("POST /api/transfers", s.handleTransfer)
	mux.HandleFunc("POST /api/subscriptions", s.handleCreateSubscription)
	mux.HandleFunc("GET /api/subscriptions", s.handleListSubscriptions)
	mux.HandleFunc("DELETE /api/subscriptions/{id}", s.handleCancelSubscription)
	mux.HandleFunc("POST /api/salaries", s.handleCreateSalary)
	mux.HandleFunc("GET /api/salaries", s.handleListSalaries)
	mux.HandleFunc("PUT /api/salaries/{id}", s.handleUpdateSalary)
	mux.HandleFunc("DELETE /api/salaries/{id}", s.handleEndSalary)
	mux.HandleFunc("POST /api/loans", s.handleCreateLoan)
	mux.HandleFunc("GET /api/loans", s.handleListLoans)
	mux.HandleFunc("GET /api/loans/{id}", s.handleGetLoan)
	mux.HandleFunc("PUT /api/loans/{id}", s.handleUpdateLoan)
	mux.HandleFunc("POST /api/loans/{id}/statements", s.handleLoanStatement)
	mux.HandleFunc("POST /api/accounts/{id}/imports", s.handleImport)
	mux.HandleFunc("PUT /api/accounts/{id}/profile", s.handleMoveAccount)
	mux.HandleFunc("PUT /api/salaries/{id}/profile", s.handleMoveSalary)
}

// fail traduz o erro de uma operação na resposta HTTP.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	svc.Fail(w, r, s.log, err)
}

func (s *Service) handleCreateAccount(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	var req CreateAccountRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	account, created, err := s.CreateAccount(r.Context(), profileID, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/accounts/"+account.ID.String())
	status := http.StatusCreated
	if !created {
		// O id do pedido já existia: a conta devolvida é a que já estava lá.
		status = http.StatusOK
	}
	svc.WriteJSON(w, status, account)
}

func (s *Service) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	accounts, err := s.ListAccounts(r.Context(), profileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Service) handleGetAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	account, err := s.GetAccount(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, account)
}

func (s *Service) handleRecordTransaction(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req CreateTransactionRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	transaction, err := s.RecordTransaction(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, transaction)
}

func (s *Service) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	limit := defaultPage
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var err error
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > maxPage {
			svc.WriteError(w, http.StatusBadRequest, "limit deve ser um número de 1 a "+strconv.Itoa(maxPage))
			return
		}
	}
	transactions, err := s.ListTransactions(r.Context(), id, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"transactions": transactions})
}

func (s *Service) handleRecordSnapshot(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req CreateSnapshotRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	snapshot, err := s.RecordSnapshot(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, snapshot)
}

func (s *Service) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	snapshots, err := s.ListSnapshots(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"snapshots": snapshots})
}

func (s *Service) handleTransfer(w http.ResponseWriter, r *http.Request) {
	var req CreateTransferRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	transfer, err := s.Transfer(r.Context(), req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, transfer)
}

func (s *Service) handleCreateSubscription(w http.ResponseWriter, r *http.Request) {
	var req CreateSubscriptionRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	subscription, err := s.CreateSubscription(r.Context(), req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, subscription)
}

func (s *Service) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	list, err := s.ListSubscriptions(r.Context(), profileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, list)
}

func (s *Service) handleCancelSubscription(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	if err := s.CancelSubscription(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleCreateSalary(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	var req SalaryRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	salary, created, err := s.CreateSalary(r.Context(), profileID, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/salaries/"+salary.ID.String())
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	svc.WriteJSON(w, status, salary)
}

func (s *Service) handleListSalaries(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	list, err := s.ListSalaries(r.Context(), profileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, list)
}

func (s *Service) handleUpdateSalary(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req SalaryRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	salary, err := s.UpdateSalary(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, salary)
}

func (s *Service) handleEndSalary(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	if err := s.EndSalary(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleCreateLoan(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	var req CreateLoanRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	loan, created, err := s.CreateLoan(r.Context(), profileID, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/loans/"+loan.ID.String())
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	svc.WriteJSON(w, status, loan)
}

func (s *Service) handleListLoans(w http.ResponseWriter, r *http.Request) {
	profileID, ok := s.profileOf(w, r)
	if !ok {
		return
	}
	loans, err := s.ListLoans(r.Context(), profileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"loans": loans})
}

func (s *Service) handleGetLoan(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	loan, err := s.GetLoan(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, loan)
}

func (s *Service) handleUpdateLoan(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req LoanTerms
	if !svc.Decode(w, r, &req) {
		return
	}
	loan, err := s.UpdateLoanTerms(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, loan)
}

func (s *Service) handleLoanStatement(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req LoanStatementRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	loan, err := s.RecordLoanStatement(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusCreated, loan)
}

func (s *Service) handleImport(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	var req ImportRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	result, err := s.ImportStatement(r.Context(), id, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, result)
}
