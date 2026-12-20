package payments

import (
	"context"
	"errors"
	"net/http"

	"vyshmarket/internal/domain"
	"vyshmarket/internal/httpapi"
)

type Service interface {
	Create(context.Context, domain.UserID) (Account, error)
	TopUp(context.Context, domain.UserID, domain.Amount) (Account, error)
	Get(context.Context, domain.UserID) (Account, error)
}

type handler struct {
	service Service
}

func Handler(service Service) http.Handler {
	s := handler{service: service}
	mux := http.NewServeMux()
	mux.HandleFunc("/accounts", httpapi.Methods(map[string]http.HandlerFunc{"POST": s.create}))
	mux.HandleFunc("/accounts/top-up", httpapi.Methods(map[string]http.HandlerFunc{"POST": s.topUp}))
	mux.HandleFunc("/accounts/balance", httpapi.Methods(map[string]http.HandlerFunc{"GET": s.balance}))
	mux.HandleFunc("/", httpapi.NotFound)
	return mux
}

func (s handler) create(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	account, err := s.service.Create(r.Context(), userID)
	if errors.Is(err, ErrAccountExists) {
		httpapi.Error(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		httpapi.InternalError(w, err)
		return
	}
	httpapi.JSON(w, http.StatusCreated, account)
}

func (s handler) topUp(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	var request struct {
		Amount domain.Amount `json:"amount"`
	}
	if !httpapi.Decode(w, r, &request) {
		return
	}
	if !request.Amount.Valid() {
		httpapi.Error(w, http.StatusBadRequest, "positive integer amount required")
		return
	}
	account, err := s.service.TopUp(r.Context(), userID, request.Amount)
	writeAccount(w, account, err)
}

func (s handler) balance(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpapi.UserID(w, r)
	if !ok {
		return
	}
	account, err := s.service.Get(r.Context(), userID)
	writeAccount(w, account, err)
}

func writeAccount(w http.ResponseWriter, account Account, err error) {
	switch {
	case errors.Is(err, ErrAccountNotFound):
		httpapi.Error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrBalanceLimit):
		httpapi.Error(w, http.StatusConflict, err.Error())
	case err != nil:
		httpapi.InternalError(w, err)
	default:
		httpapi.JSON(w, http.StatusOK, account)
	}
}
