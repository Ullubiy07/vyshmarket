package domain

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type UserID string
type OrderID string
type Amount int64
type OrderStatus string

var ErrInvalidAmount = errors.New("positive integer amount required")

const (
	New       OrderStatus = "NEW"
	Finished  OrderStatus = "FINISHED"
	Cancelled OrderStatus = "CANCELLED"

	MaxAmount Amount = 9_000_000_000_000_000
)

func ParseUserID(value string) (UserID, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return "", errors.New("X-User-ID is required (1–128 bytes)")
	}
	return UserID(value), nil
}

func NewOrderID() OrderID {
	return OrderID(uuid.NewString())
}

func ParseOrderID(value string) (OrderID, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		return "", err
	}
	return OrderID(id.String()), nil
}

func (a Amount) Valid() bool {
	return a > 0 && a <= MaxAmount
}
