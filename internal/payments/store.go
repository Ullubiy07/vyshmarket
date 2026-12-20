package payments

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"vyshmarket/internal/broker"
	"vyshmarket/internal/domain"
	"vyshmarket/internal/events"
	"vyshmarket/internal/outbox"
)

const Schema = `
CREATE TABLE IF NOT EXISTS accounts (
    user_id TEXT PRIMARY KEY,
    balance BIGINT NOT NULL DEFAULT 0 CHECK (balance BETWEEN 0 AND 9000000000000000)
);
CREATE TABLE IF NOT EXISTS inbox (
    order_id UUID PRIMARY KEY,
    user_id TEXT NOT NULL,
    amount BIGINT NOT NULL CHECK (amount BETWEEN 1 AND 9000000000000000),
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS inbox_pending ON inbox (received_at, order_id)
    WHERE processed_at IS NULL;
` + outbox.Schema

var (
	ErrAccountExists   = errors.New("account already exists")
	ErrAccountNotFound = errors.New("account not found")
	ErrBalanceLimit    = errors.New("balance limit exceeded")
)

type Account struct {
	UserID  domain.UserID `json:"user_id"`
	Balance domain.Amount `json:"balance"`
}

type Store struct {
	DB *sql.DB
}

func (s Store) Create(ctx context.Context, userID domain.UserID) (Account, error) {
	account := Account{UserID: userID}
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO accounts (user_id) VALUES ($1)
		ON CONFLICT (user_id) DO NOTHING RETURNING balance
	`, userID).Scan(&account.Balance)
	if err == sql.ErrNoRows {
		err = ErrAccountExists
	}
	return account, err
}

func (s Store) Get(ctx context.Context, userID domain.UserID) (Account, error) {
	account := Account{UserID: userID}
	err := s.DB.QueryRowContext(ctx, "SELECT balance FROM accounts WHERE user_id = $1", userID).Scan(&account.Balance)
	if err == sql.ErrNoRows {
		err = ErrAccountNotFound
	}
	return account, err
}

func (s Store) TopUp(ctx context.Context, userID domain.UserID, amount domain.Amount) (Account, error) {
	if !amount.Valid() {
		return Account{}, domain.ErrInvalidAmount
	}
	account := Account{UserID: userID}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Account{}, err
	}
	defer tx.Rollback()
	// The same account row is locked during both credits and debits.
	err = tx.QueryRowContext(ctx, "SELECT balance FROM accounts WHERE user_id = $1 FOR UPDATE", userID).Scan(&account.Balance)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrAccountNotFound
	}
	if err != nil {
		return Account{}, err
	}
	if amount > domain.MaxAmount-account.Balance {
		return Account{}, ErrBalanceLimit
	}
	err = tx.QueryRowContext(ctx, "UPDATE accounts SET balance = balance + $2 WHERE user_id = $1 RETURNING balance",
		userID, amount).Scan(&account.Balance)
	if err != nil {
		return Account{}, err
	}
	return account, tx.Commit()
}

func (s Store) Receive(ctx context.Context, payload []byte) error {
	var request events.PaymentRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return fmt.Errorf("%w: %v", broker.ErrInvalidMessage, err)
	}
	id, err := domain.ParseOrderID(string(request.OrderID))
	_, userErr := domain.ParseUserID(string(request.UserID))
	if err != nil || userErr != nil || !request.Amount.Valid() {
		return broker.ErrInvalidMessage
	}
	// The order ID is the business idempotency key, independent of delivery count.
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO inbox (order_id, user_id, amount) VALUES ($1, $2, $3)
		ON CONFLICT (order_id) DO NOTHING
	`, id, request.UserID, request.Amount)
	return err
}

func (s Store) RunInbox(ctx context.Context) {
	for ctx.Err() == nil {
		processed, err := s.ProcessNext(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("inbox: %v", err)
		}
		if processed && err == nil {
			continue
		}
		delay := 200 * time.Millisecond
		if err != nil {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
}

func (s Store) ProcessNext(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var request events.PaymentRequest
	err = tx.QueryRowContext(ctx, `
		SELECT order_id, user_id, amount FROM inbox WHERE processed_at IS NULL
		ORDER BY received_at, order_id LIMIT 1 FOR UPDATE SKIP LOCKED
	`).Scan(&request.OrderID, &request.UserID, &request.Amount)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	result := events.PaymentResult{
		OrderID: request.OrderID, UserID: request.UserID, Status: domain.Cancelled,
	}
	var balance domain.Amount
	err = tx.QueryRowContext(ctx, "SELECT balance FROM accounts WHERE user_id = $1 FOR UPDATE", request.UserID).Scan(&balance)
	switch {
	case err == sql.ErrNoRows:
		result.Reason = "account_not_found"
	case err != nil:
		return false, err
	case balance < request.Amount:
		result.Reason = "insufficient_funds"
	default:
		if _, err = tx.ExecContext(ctx, "UPDATE accounts SET balance = balance - $2 WHERE user_id = $1",
			request.UserID, request.Amount); err != nil {
			return false, err
		}
		result.Status = domain.Finished
	}

	if err := outbox.Insert(ctx, tx, string(request.OrderID), result); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE inbox SET processed_at = now() WHERE order_id = $1", request.OrderID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
