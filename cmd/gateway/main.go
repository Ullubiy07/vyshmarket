package main

import (
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"vyshmarket/internal/app"
	"vyshmarket/internal/httpapi"
	"vyshmarket/internal/web"
)

func proxy(address string) (*httputil.ReverseProxy, error) {
	target, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	p := httputil.NewSingleHostReverseProxy(target)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 10 * time.Second
	p.Transport = transport
	p.ModifyResponse = func(response *http.Response) error {
		if response.StatusCode >= 500 {
			return fmt.Errorf("upstream returned %d", response.StatusCode)
		}
		return nil
	}
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("proxy %s: %v", target.Host, err)
		httpapi.Error(w, http.StatusBadGateway, "service unavailable")
	}
	return p, nil
}

func run() error {
	ctx, cancel := app.Context()
	defer cancel()

	orders, err := proxy(app.Env("ORDERS_URL", "http://orders:8080"))
	if err != nil {
		return err
	}
	payments, err := proxy(app.Env("PAYMENTS_URL", "http://payments:8080"))
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/orders", orders)
	mux.Handle("/orders/", orders)
	mux.Handle("/accounts", payments)
	mux.Handle("/accounts/", payments)
	web.Register(mux)
	mux.HandleFunc("/", httpapi.NotFound)
	return app.Run(ctx, mux)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
