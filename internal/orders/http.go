package orders

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"vyshmarket/internal/domain"
	"vyshmarket/internal/httpapi"
)

type Service interface {
	Create(context.Context, domain.UserID, domain.Amount, string) (Order, error)
	List(context.Context, domain.UserID) ([]Order, error)
	Get(context.Context, domain.UserID, domain.OrderID) (Order, error)
}

type handler struct {
	service Service
}

func Handler(service Service) http.Handler {
	s := handler{service: service}
	mux := http.NewServeMux()
	mux.HandleFunc("/orders", httpapi.Methods(map[string]http.HandlerFunc{"POST": s.create, "GET": s.list}))
	mux.HandleFunc("/orders/{id}", httpapi.Methods(map[string]http.HandlerFunc{"GET": s.get}))
	mux.HandleFunc("/", httpapi.NotFound)
	return mux
}

func (s handler) create(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	var request struct {
		Amount      domain.Amount `json:"amount"`
		Description string        `json:"description"`
	}
	if !httpapi.Decode(w, r, &request) {
		return
	}
	request.Description = strings.TrimSpace(request.Description)
	if !request.Amount.Valid() || request.Description == "" || len(request.Description) > 1000 {
		httpapi.Error(w, http.StatusBadRequest, "positive amount and description (1–1000 bytes) required")
		return
	}
	order, err := s.service.Create(r.Context(), userID, request.Amount, request.Description)
	if err != nil {
		httpapi.InternalError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, order)
}

func (s handler) list(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	orders, err := s.service.List(r.Context(), userID)
	if err != nil {
		httpapi.InternalError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, orders)
}

func (s handler) get(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	id, err := domain.ParseOrderID(r.PathValue("id"))
	if err != nil {
		httpapi.Error(w, http.StatusBadRequest, "invalid order ID")
		return
	}
	order, err := s.service.Get(r.Context(), userID, id)
	if errors.Is(err, ErrOrderNotFound) {
		httpapi.Error(w, http.StatusNotFound, "order not found")
		return
	}
	if err != nil {
		httpapi.InternalError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, order)
}
