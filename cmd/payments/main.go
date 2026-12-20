package main

import (
	"context"
	"log"
	"os"

	"vyshmarket/internal/app"
	"vyshmarket/internal/broker"
	"vyshmarket/internal/events"
	"vyshmarket/internal/outbox"
	"vyshmarket/internal/payments"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := app.Context()
	defer cancel()
	db, err := app.OpenDB(ctx, payments.Schema)
	if err != nil {
		return err
	}
	defer db.Close()
	store := payments.Store{DB: db}
	brokerURL := os.Getenv("AMQP_URL")
	publisher := broker.NewPublisher(brokerURL, events.PaymentResults)
	defer publisher.Close()

	return app.Run(ctx, payments.Handler(store),
		func(ctx context.Context) { outbox.Run(ctx, db, publisher) },
		func(ctx context.Context) { broker.Consume(ctx, brokerURL, events.PaymentRequests, store.Receive) },
		store.RunInbox,
	)
}
