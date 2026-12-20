package outbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"time"
)

const Schema = `
CREATE TABLE IF NOT EXISTS outbox (
    id TEXT PRIMARY KEY,
    payload BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS outbox_pending ON outbox (created_at, id)
    WHERE published_at IS NULL;
`

func Insert(ctx context.Context, tx *sql.Tx, id string, message any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO outbox (id, payload) VALUES ($1, $2)", id, payload)
	return err
}

type Publisher interface {
	Publish(context.Context, string, []byte) error
}

func Run(ctx context.Context, db *sql.DB, publisher Publisher) {
	for ctx.Err() == nil {
		processed, err := publishNext(ctx, db, publisher)
		if err != nil && ctx.Err() == nil {
			log.Printf("outbox: %v", err)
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

func publishNext(ctx context.Context, db *sql.DB, publisher Publisher) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var id string
	var payload []byte
	err = tx.QueryRowContext(ctx, `
		SELECT id, payload FROM outbox WHERE published_at IS NULL
		ORDER BY created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
	`).Scan(&id, &payload)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := publisher.Publish(ctx, id, payload); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE outbox SET published_at = now() WHERE id = $1", id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
