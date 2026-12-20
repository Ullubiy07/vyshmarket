package broker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

var ErrInvalidMessage = errors.New("invalid message")

func connect(url, queue string) (*amqp.Connection, *amqp.Channel, error) {
	conn, err := amqp.DialConfig(url, amqp.Config{
		Heartbeat: 10 * time.Second,
		Dial:      amqp.DefaultDial(5 * time.Second),
	})
	if err != nil {
		return nil, nil, err
	}
	ch, err := conn.Channel()
	if err == nil {
		_, err = ch.QueueDeclare(queue, true, false, false, false, nil)
	}
	if err != nil {
		_ = conn.CloseDeadline(time.Now().Add(2 * time.Second))
		return nil, nil, err
	}
	return conn, ch, nil
}

// Publisher is used by one outbox worker. A new connection is opened after a failure.
type Publisher struct {
	url     string
	queue   string
	conn    *amqp.Connection
	ch      *amqp.Channel
	returns <-chan amqp.Return
}

func NewPublisher(url, queue string) *Publisher {
	return &Publisher{url: url, queue: queue}
}

func (p *Publisher) Close() {
	if p.conn != nil {
		_ = p.conn.CloseDeadline(time.Now().Add(2 * time.Second))
	}
	p.conn, p.ch, p.returns = nil, nil, nil
}

func (p *Publisher) Publish(ctx context.Context, id string, body []byte) error {
	if p.ch == nil || p.ch.IsClosed() {
		p.Close()
		var err error
		p.conn, p.ch, err = connect(p.url, p.queue)
		if err != nil {
			return err
		}
		if err = p.ch.Confirm(false); err != nil {
			p.Close()
			return err
		}
		p.returns = p.ch.NotifyReturn(make(chan amqp.Return, 1))
	}

	confirmation, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, "", p.queue, true, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    id,
		Body:         body,
	})
	if err == nil {
		var acknowledged bool
		acknowledged, err = confirmation.WaitContext(ctx)
		if err == nil && !acknowledged {
			err = errors.New("broker did not confirm publication")
		}
	}
	if err == nil {
		select {
		case returned := <-p.returns:
			err = fmt.Errorf("message returned: %s", returned.ReplyText)
		default:
		}
	}
	if err != nil {
		p.Close()
	}
	return err
}

// Consume acknowledges a delivery only after the receiving service commits its work.
func Consume(ctx context.Context, url, queue string, handle func(context.Context, []byte) error) {
	for ctx.Err() == nil {
		if err := consumeSession(ctx, url, queue, handle); err != nil && ctx.Err() == nil {
			log.Printf("consume %s: %v", queue, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func consumeSession(ctx context.Context, url, queue string, handle func(context.Context, []byte) error) error {
	conn, ch, err := connect(url, queue)
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseDeadline(time.Now().Add(2 * time.Second)) }()
	if err := ch.Qos(1, 0, false); err != nil {
		return err
	}
	deliveries, err := ch.ConsumeWithContext(ctx, queue, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	for delivery := range deliveries {
		err := handle(ctx, delivery.Body)
		switch {
		case err == nil:
			if err := delivery.Ack(false); err != nil {
				return err
			}
		case errors.Is(err, ErrInvalidMessage):
			log.Printf("reject %s message %s: %v", queue, delivery.MessageId, err)
			if err := delivery.Reject(false); err != nil {
				return err
			}
		default:
			// Closing the channel also requeues any unacknowledged delivery.
			_ = delivery.Nack(false, true)
			return err
		}
	}
	return errors.New("delivery channel closed")
}
