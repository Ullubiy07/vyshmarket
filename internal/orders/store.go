package orders

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"vyshmarket/internal/broker"
	"vyshmarket/internal/domain"
	"vyshmarket/internal/events"
	"vyshmarket/internal/outbox"
)

const Schema = `
CREATE TABLE IF NOT EXISTS orders (
    id UUID PRIMARY KEY,
    user_id TEXT NOT NULL,
    amount BIGINT NOT NULL CHECK (amount BETWEEN 1 AND 9000000000000000),
    description TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('NEW', 'FINISHED', 'CANCELLED')),
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS orders_user ON orders (user_id, created_at DESC, id);
` + outbox.Schema

type Order struct {
	ID          domain.OrderID     `json:"id"`
	UserID      domain.UserID      `json:"user_id"`
	Amount      domain.Amount      `json:"amount"`
	Description string             `json:"description"`
	Status      domain.OrderStatus `json:"status"`
	Reason      string             `json:"reason,omitempty"`
	CreatedAt   time.Time          `json:"created_at"`
}

var (
	ErrOrderNotFound      = errors.New("order not found")
	ErrInvalidDescription = errors.New("description (1–1000 bytes) required")
)

type Store struct {
	DB *sql.DB
}

func (s Store) Create(ctx context.Context, userID domain.UserID, amount domain.Amount, description string) (Order, error) {
	if !amount.Valid() {
		return Order{}, domain.ErrInvalidAmount
	}
	description = strings.TrimSpace(description)
	if description == "" || len(description) > 1000 || strings.ContainsRune(description, 0) {
		return Order{}, ErrInvalidDescription
	}
	order := Order{
		ID: domain.NewOrderID(), UserID: userID, Amount: amount,
		Description: description, Status: domain.New,
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `
		INSERT INTO orders (id, user_id, amount, description, status)
		VALUES ($1, $2, $3, $4, $5) RETURNING created_at
	`, order.ID, order.UserID, order.Amount, order.Description, order.Status).Scan(&order.CreatedAt)
	if err != nil {
		return Order{}, err
	}
	request := events.PaymentRequest{OrderID: order.ID, UserID: userID, Amount: amount}
	if err := outbox.Insert(ctx, tx, string(order.ID), request); err != nil {
		return Order{}, err
	}
	return order, tx.Commit()
}

const orderColumns = "id, user_id, amount, description, status, reason, created_at"

type scanner interface {
	Scan(...any) error
}

func scanOrder(row scanner) (Order, error) {
	var order Order
	err := row.Scan(&order.ID, &order.UserID, &order.Amount, &order.Description,
		&order.Status, &order.Reason, &order.CreatedAt)
	return order, err
}

func (s Store) Get(ctx context.Context, userID domain.UserID, id domain.OrderID) (Order, error) {
	order, err := scanOrder(s.DB.QueryRowContext(ctx,
		"SELECT "+orderColumns+" FROM orders WHERE user_id = $1 AND id = $2", userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, ErrOrderNotFound
	}
	return order, err
}

func (s Store) List(ctx context.Context, userID domain.UserID) ([]Order, error) {
	rows, err := s.DB.QueryContext(ctx,
		"SELECT "+orderColumns+" FROM orders WHERE user_id = $1 ORDER BY created_at DESC, id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	orders := make([]Order, 0)
	for rows.Next() {
		order, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	return orders, rows.Err()
}

func (s Store) ApplyResult(ctx context.Context, payload []byte) error {
	var result events.PaymentResult
	if err := json.Unmarshal(payload, &result); err != nil {
		return fmt.Errorf("%w: %v", broker.ErrInvalidMessage, err)
	}
	id, err := domain.ParseOrderID(string(result.OrderID))
	_, userErr := domain.ParseUserID(string(result.UserID))
	if err != nil || userErr != nil ||
		(result.Status != domain.Finished && result.Status != domain.Cancelled) {
		return broker.ErrInvalidMessage
	}
	// A terminal status cannot be overwritten by a duplicate delivery.
	_, err = s.DB.ExecContext(ctx, `
		UPDATE orders SET status = $1, reason = $2
		WHERE id = $3 AND user_id = $4 AND status = 'NEW'
	`, result.Status, result.Reason, id, result.UserID)
	return err
}
