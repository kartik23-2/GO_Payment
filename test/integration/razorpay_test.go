package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/razorpay"
)

func TestRazorpayTestModeEndToEndAndIdempotentSettlement(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	// Reset razorpay_orders as well.
	if _, err := h.adminPool.Exec(ctx, `TRUNCATE TABLE razorpay_orders CASCADE`); err != nil {
		t.Fatalf("truncate razorpay_orders: %v", err)
	}

	const (
		rzpKeyID     = "rzp_test_sandbox_001"
		rzpKeySecret = "rzp_test_secret_abc123"
		rzpWHSecret  = "rzp_wh_secret_xyz789"
		orderID      = "order_test_999"
		paymentID    = "pay_test_888"
	)

	mockRzp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/orders":
			_ = json.NewEncoder(w).Encode(razorpay.OrderResponse{
				ID:       orderID,
				Amount:   50_000,
				Currency: "INR",
				Status:   "created",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/payments/"+paymentID:
			_ = json.NewEncoder(w).Encode(razorpay.PaymentResponse{
				ID:       paymentID,
				Amount:   50_000,
				Currency: "INR",
				Status:   "captured",
				OrderID:  orderID,
				Method:   "upi",
				Captured: true,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockRzp.Close()

	rzpClient := razorpay.NewClient(mockRzp.URL, rzpKeyID, rzpKeySecret, rzpWHSecret, false)
	rzpSvc := razorpay.NewService(h.apiPool, h.ledgerPool, rzpClient, accounts.NewRepository(), h.ledgerSvc, h.auditRepo)
	rzpHandler := razorpay.NewHandler(rzpSvc)

	e := echo.New()
	v1Public := e.Group("/v1")
	rzpHandler.RegisterPublicRoutes(e, v1Public)

	aliceActor := auth.Actor{UserID: uuid.New(), Roles: []string{auth.RoleCustomer}}
	aliceAcc, err := h.accSvc.Create(ctx, aliceActor, accounts.CreateAccountRequest{
		AccountType: "user",
		Currency:    "INR",
	})
	if err != nil {
		t.Fatalf("create alice account: %v", err)
	}

	orderResp, err := rzpSvc.CreateDepositOrder(ctx, aliceActor, razorpay.CreateDepositRequest{
		TargetAccountID: aliceAcc.ID,
		AmountMinor:     50_000,
		Currency:        "INR",
	})
	if err != nil {
		t.Fatalf("create deposit order: %v", err)
	}
	if orderResp.RazorpayOrderID != orderID || orderResp.CheckoutPath != "/pay/"+orderID {
		t.Fatalf("unexpected order response: %+v", orderResp)
	}

	// Render Checkout HTML page
	pageReq := httptest.NewRequest(http.MethodGet, orderResp.CheckoutPath, nil)
	pageRec := httptest.NewRecorder()
	e.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "checkout.razorpay.com") {
		t.Fatalf("expected checkout HTML page (200), got %d", pageRec.Code)
	}

	// Tampered signature must be rejected with 401
	badBody, _ := json.Marshal(razorpay.VerifyPaymentRequest{
		RazorpayOrderID:   orderID,
		RazorpayPaymentID: paymentID,
		RazorpaySignature: "deadbeef",
	})
	badReq := httptest.NewRequest(http.MethodPost, "/v1/payments/razorpay/verify-checkout", bytes.NewReader(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	e.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for tampered signature, got %d", badRec.Code)
	}

	// Race checkout verify callback AND Razorpay payment.captured webhook simultaneously!
	validSig := razorpay.ComputePaymentSignature(rzpKeySecret, orderID, paymentID)
	verifyBody, _ := json.Marshal(razorpay.VerifyPaymentRequest{
		RazorpayOrderID:   orderID,
		RazorpayPaymentID: paymentID,
		RazorpaySignature: validSig,
	})

	whBody, _ := json.Marshal(map[string]any{
		"event": "payment.captured",
		"payload": map[string]any{
			"payment": map[string]any{
				"entity": map[string]any{
					"id":       paymentID,
					"order_id": orderID,
					"amount":   50_000,
					"currency": "INR",
					"status":   "captured",
					"captured": true,
				},
			},
		},
	})
	whSig := razorpay.ComputeWebhookSignature(rzpWHSecret, whBody)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/v1/payments/razorpay/verify-checkout", bytes.NewReader(verifyBody))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("verify-checkout returned %d: %s", rec.Code, rec.Body.String())
		}
	}()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/v1/webhooks/razorpay", bytes.NewReader(whBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Razorpay-Event-Id", "evt_rzp_001")
		req.Header.Set("X-Razorpay-Signature", whSig)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("razorpay webhook returned %d: %s", rec.Code, rec.Body.String())
		}
	}()
	wg.Wait()

	// Wallet must be credited EXACTLY ONCE (50,000, NOT 100,000)!
	bal, err := h.ledgerSvc.GetBalance(ctx, aliceAcc.ID)
	if err != nil {
		t.Fatalf("get alice balance: %v", err)
	}
	if bal.PostedMinor != 50_000 || bal.AvailableMinor != 50_000 {
		t.Fatalf("expected exactly 50000 minor units after concurrent checkout+webhook, got %+v", bal)
	}

	var fundingCount int
	if err := h.adminPool.QueryRow(ctx, `SELECT COUNT(*) FROM transfers WHERE kind = 'funding' AND provider_reference = $1`, paymentID).Scan(&fundingCount); err != nil {
		t.Fatalf("count funding transfers: %v", err)
	}
	if fundingCount != 1 {
		t.Fatalf("expected exactly 1 funding transfer, got %d", fundingCount)
	}

	inv, err := h.ledgerSvc.CheckInvariants(ctx)
	if err != nil || !inv.Balanced {
		t.Fatalf("ledger invariants violated: inv=%+v err=%v", inv, err)
	}
}
