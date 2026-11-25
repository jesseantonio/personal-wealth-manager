package orders

import (
	"net/http"
	"strconv"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/svc"
	"github.com/jesseantonio/personal-wealth-manager/services/core/internal/profile"
)

// Routes registra a API de ordens.
//
// A API é assíncrona (requisito R3): POST responde 202 com o id da ordem, e o
// cliente consulta o andamento em GET /api/orders/{id}.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/orders", s.handleCreate)
	mux.HandleFunc("GET /api/orders", s.handleList)
	mux.HandleFunc("GET /api/assets", s.handleAssets)
	mux.HandleFunc("GET /api/orders/{id}", s.handleGet)
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if !svc.Decode(w, r, &req) {
		return
	}

	orderID, status, err := s.Create(r.Context(), req)
	switch {
	case err != nil:
		svc.Fail(w, r, s.log, err)
	case status == StatusRejected:
		// Sem saldo (ou sem quantidade, na venda): nada foi reservado. A ordem
		// fica registrada como recusada.
		reason := "saldo insuficiente"
		if req.Side == sideSell {
			reason = "quantidade insuficiente"
		}
		svc.WriteJSON(w, http.StatusConflict, map[string]any{
			"error":   reason,
			"orderId": orderID,
			"status":  status,
		})
	default:
		w.Header().Set("Location", "/api/orders/"+orderID.String())
		svc.WriteJSON(w, http.StatusAccepted, map[string]any{
			"orderId": orderID,
			"status":  status,
		})
	}
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	id, ok := svc.PathID(w, r)
	if !ok {
		return
	}
	order, err := s.Get(r.Context(), id)
	if err != nil {
		svc.Fail(w, r, s.log, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, order)
}

// Quantas ordens a lista devolve: o padrão e o máximo.
const (
	defaultPage = 50
	maxPage     = 200
)

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	limit := defaultPage
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var err error
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 || limit > maxPage {
			svc.WriteError(w, http.StatusBadRequest, "limit deve ser um número de 1 a "+strconv.Itoa(maxPage))
			return
		}
	}
	profileID, err := profile.From(r)
	if err != nil {
		svc.Fail(w, r, s.log, err)
		return
	}
	orders, err := s.List(r.Context(), profileID, limit)
	if err != nil {
		svc.Fail(w, r, s.log, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"orders": orders})
}

func (s *Service) handleAssets(w http.ResponseWriter, r *http.Request) {
	assets, err := s.Assets(r.Context())
	if err != nil {
		svc.Fail(w, r, s.log, err)
		return
	}
	svc.WriteJSON(w, http.StatusOK, map[string]any{"assets": assets})
}
