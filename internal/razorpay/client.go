package razorpay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var (
	ErrNotConfigured      = errors.New("razorpay test mode credentials are not configured")
	ErrLiveKeyBlocked     = errors.New("live razorpay key blocked when RAZORPAY_ALLOW_LIVE is false")
	ErrInvalidSignature   = errors.New("invalid razorpay HMAC signature")
	ErrRazorpayAPIError   = errors.New("razorpay API request failed")
	ErrOrderAmountMismach = errors.New("payment amount or currency does not match order")
)

// CreateOrderInput defines the Razorpay Orders API payload.
type CreateOrderInput struct {
	AmountMinor int64             `json:"amount"`
	Currency    string            `json:"currency"`
	Receipt     string            `json:"receipt"`
	Notes       map[string]string `json:"notes,omitempty"`
}

// OrderResponse represents the subset of Razorpay Order fields used by the platform.
type OrderResponse struct {
	ID         string `json:"id"`
	Entity     string `json:"entity"`
	Amount     int64  `json:"amount"`
	AmountPaid int64  `json:"amount_paid"`
	AmountDue  int64  `json:"amount_due"`
	Currency   string `json:"currency"`
	Receipt    string `json:"receipt"`
	Status     string `json:"status"`
	CreatedAt  int64  `json:"created_at"`
}

// PaymentResponse represents a Razorpay Payment entity fetched from GET /payments/:id.
type PaymentResponse struct {
	ID       string `json:"id"`
	Entity   string `json:"entity"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Status   string `json:"status"`
	OrderID  string `json:"order_id"`
	Method   string `json:"method"`
	Captured bool   `json:"captured"`
}

// Client wraps HTTP calls to Razorpay's REST API and HMAC signature verification.
type Client struct {
	baseURL       string
	keyID         string
	keySecret     string
	webhookSecret string
	allowLive     bool
	httpClient    *http.Client
}

// NewClient creates a Razorpay Client.
func NewClient(baseURL, keyID, keySecret, webhookSecret string, allowLive bool) *Client {
	if baseURL == "" {
		baseURL = "https://api.razorpay.com/v1"
	}
	return &Client{
		baseURL:       strings.TrimRight(baseURL, "/"),
		keyID:         strings.TrimSpace(keyID),
		keySecret:     strings.TrimSpace(keySecret),
		webhookSecret: strings.TrimSpace(webhookSecret),
		allowLive:     allowLive,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// KeyID returns the public Razorpay Key ID needed by Checkout.js.
func (c *Client) KeyID() string {
	return c.keyID
}

// EnsureReady verifies credentials are configured and enforces the test-mode safety guard.
func (c *Client) EnsureReady() error {
	if c.keyID == "" || c.keySecret == "" {
		return ErrNotConfigured
	}
	if !c.allowLive && strings.HasPrefix(c.keyID, "rzp_live_") {
		return ErrLiveKeyBlocked
	}
	return nil
}

// CreateOrder creates an order on Razorpay (must always be called outside any DB transaction).
func (c *Client) CreateOrder(ctx context.Context, in CreateOrderInput) (OrderResponse, error) {
	if err := c.EnsureReady(); err != nil {
		return OrderResponse{}, err
	}

	body, err := json.Marshal(in)
	if err != nil {
		return OrderResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/orders", bytes.NewReader(body))
	if err != nil {
		return OrderResponse{}, err
	}
	req.SetBasicAuth(c.keyID, c.keySecret)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return OrderResponse{}, fmt.Errorf("%w: %v", ErrRazorpayAPIError, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return OrderResponse{}, fmt.Errorf("%w: read body: %v", ErrRazorpayAPIError, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OrderResponse{}, fmt.Errorf("%w: status %d: %s", ErrRazorpayAPIError, resp.StatusCode, string(respBytes))
	}

	var out OrderResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return OrderResponse{}, fmt.Errorf("decode razorpay order: %w", err)
	}
	return out, nil
}

// FetchPayment retrieves payment details from Razorpay to cross-check amount, currency, and status.
func (c *Client) FetchPayment(ctx context.Context, paymentID string) (PaymentResponse, error) {
	if err := c.EnsureReady(); err != nil {
		return PaymentResponse{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/payments/"+paymentID, nil)
	if err != nil {
		return PaymentResponse{}, err
	}
	req.SetBasicAuth(c.keyID, c.keySecret)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return PaymentResponse{}, fmt.Errorf("%w: %v", ErrRazorpayAPIError, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return PaymentResponse{}, fmt.Errorf("%w: read body: %v", ErrRazorpayAPIError, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return PaymentResponse{}, fmt.Errorf("%w: status %d: %s", ErrRazorpayAPIError, resp.StatusCode, string(respBytes))
	}

	var out PaymentResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return PaymentResponse{}, fmt.Errorf("decode razorpay payment: %w", err)
	}
	return out, nil
}

// ComputePaymentSignature computes HMAC-SHA256(keySecret, orderID + "|" + paymentID).
func ComputePaymentSignature(keySecret, orderID, paymentID string) string {
	mac := hmac.New(sha256.New, []byte(keySecret))
	mac.Write([]byte(orderID))
	mac.Write([]byte("|"))
	mac.Write([]byte(paymentID))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyPaymentSignature performs constant-time validation of Checkout's razorpay_signature.
func (c *Client) VerifyPaymentSignature(orderID, paymentID, providedSignature string) error {
	if c.keySecret == "" {
		return ErrNotConfigured
	}
	if orderID == "" || paymentID == "" || providedSignature == "" {
		return ErrInvalidSignature
	}
	provided, err := hex.DecodeString(strings.TrimSpace(providedSignature))
	if err != nil {
		return ErrInvalidSignature
	}
	expectedHex := ComputePaymentSignature(c.keySecret, orderID, paymentID)
	expected, err := hex.DecodeString(expectedHex)
	if err != nil {
		return ErrInvalidSignature
	}
	if !hmac.Equal(provided, expected) {
		return ErrInvalidSignature
	}
	return nil
}

// ComputeWebhookSignature computes HMAC-SHA256(webhookSecret, rawBody).
func ComputeWebhookSignature(webhookSecret string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature performs constant-time validation of X-Razorpay-Signature.
func (c *Client) VerifyWebhookSignature(rawBody []byte, providedSignature string) error {
	if c.webhookSecret == "" {
		return ErrNotConfigured
	}
	if providedSignature == "" {
		return ErrInvalidSignature
	}
	provided, err := hex.DecodeString(strings.TrimSpace(providedSignature))
	if err != nil {
		return ErrInvalidSignature
	}
	expectedHex := ComputeWebhookSignature(c.webhookSecret, rawBody)
	expected, err := hex.DecodeString(expectedHex)
	if err != nil {
		return ErrInvalidSignature
	}
	if !hmac.Equal(provided, expected) {
		return ErrInvalidSignature
	}
	return nil
}
