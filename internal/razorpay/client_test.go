package razorpay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientGuardsAndSignatures(t *testing.T) {
	empty := NewClient("", "", "", "", false)
	if err := empty.EnsureReady(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}

	live := NewClient("", "rzp_live_123", "secret", "whsec", false)
	if err := live.EnsureReady(); !errors.Is(err, ErrLiveKeyBlocked) {
		t.Fatalf("expected ErrLiveKeyBlocked, got %v", err)
	}

	testClient := NewClient("", "rzp_test_123", "key_secret_abc", "wh_secret_xyz", false)
	if err := testClient.EnsureReady(); err != nil {
		t.Fatalf("expected test key to pass, got %v", err)
	}

	sig := ComputePaymentSignature("key_secret_abc", "order_1", "pay_1")
	if err := testClient.VerifyPaymentSignature("order_1", "pay_1", sig); err != nil {
		t.Fatalf("expected valid checkout signature, got %v", err)
	}
	if err := testClient.VerifyPaymentSignature("order_1", "pay_1", "bad_sig"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	raw := []byte(`{"event":"payment.captured"}`)
	whSig := ComputeWebhookSignature("wh_secret_xyz", raw)
	if err := testClient.VerifyWebhookSignature(raw, whSig); err != nil {
		t.Fatalf("expected valid webhook signature, got %v", err)
	}
	if err := testClient.VerifyWebhookSignature(raw, "0000"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for webhook, got %v", err)
	}
}

func TestClientHTTPOrderAndPayment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "rzp_test_key" || pass != "rzp_test_secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/orders":
			_ = json.NewEncoder(w).Encode(OrderResponse{
				ID:       "order_mock_001",
				Amount:   50_000,
				Currency: "INR",
				Status:   "created",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/payments/pay_mock_001":
			_ = json.NewEncoder(w).Encode(PaymentResponse{
				ID:       "pay_mock_001",
				Amount:   50_000,
				Currency: "INR",
				Status:   "captured",
				OrderID:  "order_mock_001",
				Captured: true,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "rzp_test_key", "rzp_test_secret", "wh_sec", false)
	ord, err := c.CreateOrder(context.Background(), CreateOrderInput{
		AmountMinor: 50_000,
		Currency:    "INR",
		Receipt:     "rcpt_1",
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	if ord.ID != "order_mock_001" {
		t.Fatalf("unexpected order id: %s", ord.ID)
	}

	pmt, err := c.FetchPayment(context.Background(), "pay_mock_001")
	if err != nil {
		t.Fatalf("fetch payment: %v", err)
	}
	if pmt.Status != "captured" || pmt.Amount != 50_000 {
		t.Fatalf("unexpected payment: %+v", pmt)
	}
}
