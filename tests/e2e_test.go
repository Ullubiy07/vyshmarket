package tests

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"

	"vyshmarket/internal/domain"
	"vyshmarket/internal/events"
	"vyshmarket/internal/orders"
	"vyshmarket/internal/payments"
)

var client = &http.Client{Timeout: 10 * time.Second}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func request[T any](t *testing.T, method, url string, headers map[string]string, body any, status int) T {
	t.Helper()
	var result T
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, url, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("%s %s: decode status %d: %v", method, url, resp.StatusCode, err)
	}
	if resp.StatusCode != status {
		t.Fatalf("%s %s: expected %d, got %d: %+v", method, url, status, resp.StatusCode, result)
	}
	return result
}

func api[T any](t *testing.T, method, path string, user domain.UserID, body any, status int) T {
	t.Helper()
	return request[T](t, method, env("BASE_URL", "http://localhost:8080")+path,
		map[string]string{"X-User-ID": string(user)}, body, status)
}

func publish(t *testing.T, queue string, id domain.OrderID, message any) {
	t.Helper()
	payload, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	result := request[struct {
		Routed bool `json:"routed"`
	}](t, http.MethodPost, env("RABBIT_URL", "http://localhost:15672")+"/api/exchanges/%2F/amq.default/publish",
		map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("market:market"))}, map[string]any{
			"properties":       map[string]any{"delivery_mode": 2, "message_id": id},
			"routing_key":      queue,
			"payload":          string(payload),
			"payload_encoding": "string",
		}, http.StatusOK)
	if !result.Routed {
		t.Fatal("message was not routed")
	}
}

func createOrder(t *testing.T, user domain.UserID, amount domain.Amount) orders.Order {
	t.Helper()
	order := api[orders.Order](t, http.MethodPost, "/orders", user,
		map[string]any{"amount": amount, "description": "Integration test"}, http.StatusCreated)
	if order.Status != domain.New {
		t.Fatalf("new order: %+v", order)
	}
	return order
}

func waitOrders(t *testing.T, user domain.UserID, ids ...domain.OrderID) map[domain.OrderID]orders.Order {
	t.Helper()
	wanted := make(map[domain.OrderID]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		list := api[[]orders.Order](t, http.MethodGet, "/orders", user, nil, http.StatusOK)
		finished := make(map[domain.OrderID]orders.Order)
		for _, order := range list {
			if wanted[order.ID] && order.Status != domain.New {
				finished[order.ID] = order
			}
		}
		if len(finished) == len(wanted) {
			return finished
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("orders did not finish: %v", ids)
	return nil
}

func assertBalance(t *testing.T, user domain.UserID, expected domain.Amount) {
	t.Helper()
	account := api[payments.Account](t, http.MethodGet, "/accounts/balance", user, nil, http.StatusOK)
	if account.Balance != expected {
		t.Fatalf("expected balance %d, got %d", expected, account.Balance)
	}
}

func assertStatus(t *testing.T, order orders.Order, status domain.OrderStatus, reason string) {
	t.Helper()
	if order.Status != status || order.Reason != reason {
		t.Fatalf("expected %s (%s), got %+v", status, reason, order)
	}
}

func TestMarketplace(t *testing.T) {
	if os.Getenv("VYSHMARKET_E2E") != "1" {
		t.Skip("start docker compose and set VYSHMARKET_E2E=1")
	}
	user := domain.UserID("test-" + uuid.NewString())
	missing := user + "-missing"

	t.Run("accounts and validation", func(t *testing.T) {
		account := api[payments.Account](t, http.MethodPost, "/accounts", user, nil, http.StatusCreated)
		if account.Balance != 0 {
			t.Fatal(account)
		}
		api[map[string]string](t, http.MethodPost, "/accounts", user, nil, http.StatusConflict)
		api[map[string]string](t, http.MethodGet, "/accounts/balance", missing, nil, http.StatusNotFound)
		api[map[string]string](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": 0}, http.StatusBadRequest)
		api[map[string]string](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": -50}, http.StatusBadRequest)
		api[map[string]string](t, http.MethodPost, "/orders", user, map[string]any{"amount": 0, "description": "Order"}, http.StatusBadRequest)
		api[map[string]string](t, http.MethodPost, "/orders", user, map[string]any{"amount": 100, "description": "bad\x00description"}, http.StatusBadRequest)
		api[map[string]string](t, http.MethodGet, "/accounts/balance", "", nil, http.StatusBadRequest)
		api[map[string]string](t, http.MethodDelete, "/accounts", user, nil, http.StatusMethodNotAllowed)
		api[map[string]string](t, http.MethodGet, "/unknown", user, nil, http.StatusNotFound)
		api[payments.Account](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": 1000}, http.StatusOK)
		assertBalance(t, user, 1000)
	})
	if t.Failed() {
		return
	}

	t.Run("payment and duplicate deliveries", func(t *testing.T) {
		order := createOrder(t, user, 400)
		assertStatus(t, waitOrders(t, user, order.ID)[order.ID], domain.Finished, "")
		api[map[string]string](t, http.MethodGet, "/orders/"+string(order.ID), missing, nil, http.StatusNotFound)
		assertBalance(t, user, 600)

		for i := 0; i < 5; i++ {
			publish(t, events.PaymentRequests, order.ID, events.PaymentRequest{
				OrderID: order.ID, UserID: user, Amount: 400,
			})
		}
		// The next order in the same queue acts as a barrier.
		barrier := createOrder(t, user, 100)
		assertStatus(t, waitOrders(t, user, barrier.ID)[barrier.ID], domain.Finished, "")
		assertBalance(t, user, 500)

		publish(t, events.PaymentResults, order.ID, events.PaymentResult{
			OrderID: order.ID, UserID: user, Status: domain.Cancelled, Reason: "test_replay",
		})
		failed := createOrder(t, user, 501)
		assertStatus(t, waitOrders(t, user, failed.ID)[failed.ID], domain.Cancelled, "insufficient_funds")
		current := api[orders.Order](t, http.MethodGet, "/orders/"+string(order.ID), user, nil, http.StatusOK)
		assertStatus(t, current, domain.Finished, "")
		assertBalance(t, user, 500)

		absent := createOrder(t, missing, 1)
		assertStatus(t, waitOrders(t, missing, absent.ID)[absent.ID], domain.Cancelled, "account_not_found")
	})
	if t.Failed() {
		return
	}

	t.Run("concurrent credits and debits", func(t *testing.T) {
		ids := make([]domain.OrderID, 20)
		t.Run("parallel operations", func(t *testing.T) {
			for i := range ids {
				t.Run(fmt.Sprintf("credit-%d", i), func(t *testing.T) {
					t.Parallel()
					api[payments.Account](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": 30}, http.StatusOK)
				})
				t.Run(fmt.Sprintf("debit-%d", i), func(t *testing.T) {
					t.Parallel()
					ids[i] = createOrder(t, user, 20).ID
				})
			}
		})
		if t.Failed() {
			return
		}
		for _, order := range waitOrders(t, user, ids...) {
			assertStatus(t, order, domain.Finished, "")
		}
		assertBalance(t, user, 700)
	})
	if t.Failed() {
		return
	}

	t.Run("competing orders cannot overdraw", func(t *testing.T) {
		ids := make([]domain.OrderID, 12)
		t.Run("parallel orders", func(t *testing.T) {
			for i := range ids {
				t.Run(fmt.Sprintf("order-%d", i), func(t *testing.T) {
					t.Parallel()
					ids[i] = createOrder(t, user, 100).ID
				})
			}
		})
		if t.Failed() {
			return
		}
		var finished, cancelled int
		for _, order := range waitOrders(t, user, ids...) {
			switch order.Status {
			case domain.Finished:
				finished++
			case domain.Cancelled:
				cancelled++
			}
		}
		if finished != 7 || cancelled != 5 {
			t.Fatalf("expected 7 finished and 5 cancelled, got %d and %d", finished, cancelled)
		}
		assertBalance(t, user, 0)
	})
}

func compose(t *testing.T, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"compose"}, args...)...)
	cmd.Dir = ".."
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, output)
	}
}

func TestBrokerRecovery(t *testing.T) {
	if os.Getenv("VYSHMARKET_RECOVERY") != "1" {
		t.Skip("set VYSHMARKET_RECOVERY=1 to stop and restart RabbitMQ in the local stack")
	}
	user := domain.UserID("recovery-" + uuid.NewString())
	api[payments.Account](t, http.MethodPost, "/accounts", user, nil, http.StatusCreated)
	api[payments.Account](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": 100}, http.StatusOK)

	t.Cleanup(func() { compose(t, "start", "rabbitmq") })
	compose(t, "stop", "rabbitmq")
	order := createOrder(t, user, 75)
	pending := api[orders.Order](t, http.MethodGet, "/orders/"+string(order.ID), user, nil, http.StatusOK)
	assertStatus(t, pending, domain.New, "")
	assertBalance(t, user, 100)

	compose(t, "start", "rabbitmq")
	assertStatus(t, waitOrders(t, user, order.ID)[order.ID], domain.Finished, "")
	assertBalance(t, user, 25)
}

func waitForAPI(t *testing.T, path string, user domain.UserID, check func(*http.Response) bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, env("BASE_URL", "http://localhost:8080")+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-User-ID", string(user))
		resp, err := client.Do(req)
		if err == nil {
			ready := resp.StatusCode == http.StatusOK && check(resp)
			resp.Body.Close()
			if ready {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("API did not recover: %s", path)
}

func waitForQueue(t *testing.T, queue string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		result := request[struct {
			Ready int `json:"messages_ready"`
		}](t, http.MethodGet, env("RABBIT_URL", "http://localhost:15672")+"/api/queues/%2F/"+queue,
			map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte("market:market"))}, nil, http.StatusOK)
		if result.Ready > 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("queue %s has no waiting deliveries", queue)
}

func TestServiceRecovery(t *testing.T) {
	if os.Getenv("VYSHMARKET_RECOVERY") != "1" {
		t.Skip("set VYSHMARKET_RECOVERY=1 to stop and restart the local services")
	}
	user := domain.UserID("service-recovery-" + uuid.NewString())
	api[payments.Account](t, http.MethodPost, "/accounts", user, nil, http.StatusCreated)
	api[payments.Account](t, http.MethodPost, "/accounts/top-up", user, map[string]int{"amount": 200}, http.StatusOK)

	t.Cleanup(func() { compose(t, "start", "payments", "orders", "rabbitmq") })
	compose(t, "stop", "payments")
	api[map[string]string](t, http.MethodGet, "/accounts/balance", user, nil, http.StatusBadGateway)
	order := createOrder(t, user, 75)
	assertStatus(t, api[orders.Order](t, http.MethodGet, "/orders/"+string(order.ID), user, nil, http.StatusOK), domain.New, "")
	waitForQueue(t, events.PaymentRequests)

	// The request is already in RabbitMQ. Payments can finish it while Orders is stopped.
	compose(t, "stop", "orders")
	compose(t, "start", "payments")
	waitForAPI(t, "/accounts/balance", user, func(resp *http.Response) bool {
		var account payments.Account
		return json.NewDecoder(resp.Body).Decode(&account) == nil && account.Balance == 125
	})
	waitForQueue(t, events.PaymentResults)
	compose(t, "restart", "rabbitmq")
	compose(t, "start", "orders")
	waitForAPI(t, "/orders", user, func(*http.Response) bool { return true })
	assertStatus(t, waitOrders(t, user, order.ID)[order.ID], domain.Finished, "")

	// Replay after restarting the service that originally processed the payment.
	compose(t, "restart", "payments")
	waitForAPI(t, "/accounts/balance", user, func(resp *http.Response) bool {
		var account payments.Account
		return json.NewDecoder(resp.Body).Decode(&account) == nil && account.Balance == 125
	})
	publish(t, events.PaymentRequests, order.ID, events.PaymentRequest{
		OrderID: order.ID, UserID: user, Amount: 75,
	})
	barrier := createOrder(t, user, 1)
	assertStatus(t, waitOrders(t, user, barrier.ID)[barrier.ID], domain.Finished, "")
	assertBalance(t, user, 124)
}
