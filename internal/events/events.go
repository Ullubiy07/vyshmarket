package events

import "vyshmarket/internal/domain"

const (
	PaymentRequests = "payment.requests"
	PaymentResults  = "payment.results"
)

type PaymentRequest struct {
	OrderID domain.OrderID `json:"order_id"`
	UserID  domain.UserID  `json:"user_id"`
	Amount  domain.Amount  `json:"amount"`
}

type PaymentResult struct {
	OrderID domain.OrderID     `json:"order_id"`
	UserID  domain.UserID      `json:"user_id"`
	Status  domain.OrderStatus `json:"status"`
	Reason  string             `json:"reason,omitempty"`
}
