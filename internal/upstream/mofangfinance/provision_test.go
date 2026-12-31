package mofangfinance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestV1StopsBeforePaymentOnCheckpointFailure(t *testing.T) {
	var settled atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/productsconfig":
			io.WriteString(w, `{"status":200,"data":{"products":{"id":11,"configoptions":[]}}}`)
		case "/v1/cart/products", "/v1/cart/clear":
			io.WriteString(w, `{"status":200}`)
		case "/v1/cart/checkout":
			settled.Add(1)
			io.WriteString(w, `{"status":200,"data":{"invoiceid":8,"orderid":9}}`)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Options: map[string]string{"api_style": "v1"}})
	c.sess.jwt, c.sess.jwtExp = t.Name(), time.Now().Add(time.Hour)
	saved := errors.New("injected failure")
	var marked bool
	c.UseSettleGuard(false, func(context.Context) error { marked = true; return nil }, nil)
	c.UseOrderInvoice("", false, func(context.Context, string) error { return saved }, nil, nil)
	req := OrderRequest{ProductID: "11", Cycle: "monthly"}
	res, err := c.CreateOrder(context.Background(), req)
	if !marked || !errors.Is(err, saved) || res == nil || res.InvoiceID != "8" || res.OrderID != "9" {
		t.Fatal("checkout evidence lost", err)
	}
	c.UseSettleGuard(true, nil, nil)
	if _, err := c.CreateOrder(context.Background(), req); err == nil || settled.Load() != 1 {
		t.Fatal("repeated an unknown checkout")
	}
}
