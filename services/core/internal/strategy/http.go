package strategy

import (
	"net/http"
	"strconv"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

// Routes registra a API dos planos DCA. As listas e os cadastros são do perfil
// do cabeçalho X-Profile-Id (ADR-036).
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/dca-plans", s.handleCreate)
	mux.HandleFunc("GET /api/dca-plans", s.handleList)
	mux.HandleFunc("DELETE /api/dca-plans/{id}", s.handleCancel)
	mux.HandleFunc("POST /api/dca-plans/{id}/run", s.handleRun)
	mux.HandleFunc("GET /api/dca-signals", s.handleSignals)
	mux.HandleFunc("POST /api/dca-signals/{id}/approve", s.handleDecide(true))
	mux.HandleFunc("POST /api/dca-signals/{id}/dismiss", s.handleDecide(false))
}

// Quantos sinais a lista devolve: o padrão e o máximo.
const (
	defaultSignals = 50
	maxSignals     = 200
)

func (s *Service) handleSignals(w http.ResponseWriter, r *http.Request) {
	profileID, err := profile.From(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit := defaultSignals
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > maxSignals {
			svc.WriteError(w, http.StatusBadRequest, "limit deve ser um número de 1 a "+strconv.Itoa(maxSignals))
			return
		}
	}
	signals, err := s.Signals(r.Context(), profileID, r.URL.Query().Get("status") == "pending", limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"signals": signals})
}

func (s *Service) handleDecide(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := svc.PathID(w, r)
		if !ok {
			return
		}
		signal, err := s.Decide(r.Context(), id, approve)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		svc.WriteJSON(w, http.StatusOK, signal)
	}
}

func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	svc.Fail(w, r, s.log, err)
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	profileID, err := profile.From(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req PlanRequest
	if !svc.Decode(w, r, &req) {
		return
	}
	plan, created, err := s.Create(r.Context(), profileID, req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	svc.WriteJSON(w, status, plan)
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	profileID, err := profile.From(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	plans, err := s.List(r.Context(), profileID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"plans": plans})
}

func (s *Service) handleCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	if err := s.Cancel(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleRun(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	signal, created, err := s.RunNow(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	svc.WriteJSON(w, status, signal)
}
