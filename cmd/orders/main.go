package main

import (
	"context"
	"log"
	"os"

	"vyshmarket/internal/app"
	"vyshmarket/internal/broker"
	"vyshmarket/internal/events"
	"vyshmarket/internal/orders"
	"vyshmarket/internal/outbox"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := app.Context()
	defer cancel()
	db, err := app.OpenDB(ctx, orders.Schema)
	if err != nil {
		return err
	}
	defer db.Close()
	store := orders.Store{DB: db}
	brokerURL := os.Getenv("AMQP_URL")
	publisher := broker.NewPublisher(brokerURL, events.PaymentRequests)
	defer publisher.Close()

	return app.Run(ctx, orders.Handler(store),
		func(ctx context.Context) { outbox.Run(ctx, db, publisher) },
		func(ctx context.Context) { broker.Consume(ctx, brokerURL, events.PaymentResults, store.ApplyResult) },
	)
}
