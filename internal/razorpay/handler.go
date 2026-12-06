package razorpay

import (
	"errors"
	"html/template"
	"io"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/ledger"
)

var checkoutPageTmpl = template.Must(template.New("checkout").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Razorpay Test Mode Deposit</title>
  <script src="https://checkout.razorpay.com/v1/checkout.js"></script>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #0f172a; color: #f8fafc; display: flex; justify-content: center; align-items: center; min-height: 100vh; margin: 0; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 12px; padding: 28px; max-width: 440px; width: 100%; box-shadow: 0 20px 50px rgba(0,0,0,0.4); }
    h1 { font-size: 1.25rem; margin: 0 0 8px; }
    .meta { color: #94a3b8; font-size: 0.9rem; margin-bottom: 18px; line-height: 1.5; }
    button { background: #2563eb; color: #fff; border: none; border-radius: 8px; padding: 12px 18px; font-size: 1rem; font-weight: 600; cursor: pointer; width: 100%; }
    button:hover { background: #1d4ed8; }
    pre { background: #020617; padding: 12px; border-radius: 8px; font-size: 0.8rem; overflow-x: auto; margin-top: 16px; display: none; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Wallet Top-Up (Razorpay Test Mode)</h1>
    <div class="meta">
      Order: <code>{{.RazorpayOrderID}}</code><br/>
      Account: <code>{{.TargetAccountID}}</code><br/>
      Amount: <strong>{{.AmountMinor}} {{.Currency}} (minor units)</strong><br/>
      Status: <strong>{{.Status}}</strong>
    </div>
    <button id="pay-btn">Pay with Razorpay Test Mode</button>
    <pre id="result"></pre>
  </div>
  <script>
    const resultEl = document.getElementById('result');
    document.getElementById('pay-btn').onclick = function (e) {
      e.preventDefault();
      const options = {
        key: "{{.KeyID}}",
        amount: "{{.AmountMinor}}",
        currency: "{{.Currency}}",
        name: "Financial Infrastructure Demo",
        description: "Test Mode Wallet Funding",
        order_id: "{{.RazorpayOrderID}}",
        handler: async function (response) {
          resultEl.style.display = 'block';
          resultEl.textContent = 'Verifying payment signature and crediting ledger...';
          const res = await fetch('/v1/payments/razorpay/verify-checkout', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(response)
          });
          const data = await res.json();
          resultEl.textContent = JSON.stringify(data, null, 2);
        }
      };
      const rzp = new Razorpay(options);
      rzp.open();
    };
  </script>
</body>
</html>`))

// Handler exposes Razorpay Test Mode order creation, verification, webhook, and Checkout UI routes.
type Handler struct {
	svc *Service
}

// NewHandler creates a razorpay Handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterProtectedRoutes mounts JWT-authenticated Razorpay endpoints under /v1.
func (h *Handler) RegisterProtectedRoutes(v1Auth *echo.Group) {
	v1Auth.POST("/payments/razorpay/orders", h.CreateOrder)
	v1Auth.GET("/payments/razorpay/orders/:order_id", h.GetOrder)
	v1Auth.POST("/payments/razorpay/verify", h.VerifyPayment)
}

// RegisterPublicRoutes mounts signature-verified webhook, Checkout callback, and browser Checkout page.
func (h *Handler) RegisterPublicRoutes(e *echo.Echo, v1Public *echo.Group) {
	v1Public.POST("/webhooks/razorpay", h.HandleWebhook)
	// Checkout.js browser callback verifies using Razorpay's HMAC-SHA256 payment signature + server API check.
	v1Public.POST("/payments/razorpay/verify-checkout", h.VerifyCheckoutCallback)
	e.GET("/pay/:order_id", h.RenderCheckoutPage)
}

// CreateOrder handles POST /v1/payments/razorpay/orders.
func (h *Handler) CreateOrder(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}

	var req CreateDepositRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid request body")
	}
	if req.TargetAccountID == uuid.Nil {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, "target_account_id is required")
	}

	resp, err := h.svc.CreateDepositOrder(c.Request().Context(), actor, req)
	if err != nil {
		return mapRazorpayError(err)
	}
	return c.JSON(http.StatusCreated, resp)
}

// GetOrder handles GET /v1/payments/razorpay/orders/:order_id.
func (h *Handler) GetOrder(c *echo.Context) error {
	resp, err := h.svc.GetOrder(c.Request().Context(), c.Param("order_id"))
	if err != nil {
		return mapRazorpayError(err)
	}
	return c.JSON(http.StatusOK, resp)
}

// VerifyPayment handles authenticated POST /v1/payments/razorpay/verify.
func (h *Handler) VerifyPayment(c *echo.Context) error {
	actor, ok := auth.ActorFromContext(c)
	if !ok {
		return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
	}
	return h.verifyAndRespond(c, &actor)
}

// VerifyCheckoutCallback handles POST /v1/payments/razorpay/verify-checkout from Checkout.js.
func (h *Handler) VerifyCheckoutCallback(c *echo.Context) error {
	return h.verifyAndRespond(c, nil)
}

func (h *Handler) verifyAndRespond(c *echo.Context, actor *auth.Actor) error {
	var req VerifyPaymentRequest
	if err := c.Bind(&req); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid verification payload")
	}

	res, err := h.svc.VerifyAndCaptureCheckout(c.Request().Context(), actor, req)
	if err != nil {
		return mapRazorpayError(err)
	}
	return c.JSON(http.StatusOK, res)
}

// HandleWebhook handles POST /v1/webhooks/razorpay using X-Razorpay-Signature verification.
func (h *Handler) HandleWebhook(c *echo.Context) error {
	sig := c.Request().Header.Get("X-Razorpay-Signature")
	eventID := c.Request().Header.Get("X-Razorpay-Event-Id")

	rawBody, err := io.ReadAll(io.LimitReader(c.Request().Body, 256*1024))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "failed to read webhook body")
	}

	out, err := h.svc.ProcessWebhook(c.Request().Context(), eventID, sig, rawBody)
	if err != nil {
		return mapRazorpayError(err)
	}
	return c.JSON(http.StatusOK, out)
}

// RenderCheckoutPage serves GET /pay/:order_id for interactive Razorpay Test Mode browser testing.
func (h *Handler) RenderCheckoutPage(c *echo.Context) error {
	order, err := h.svc.GetOrder(c.Request().Context(), c.Param("order_id"))
	if err != nil {
		return mapRazorpayError(err)
	}
	c.Response().Header().Set(echo.HeaderContentType, echo.MIMETextHTMLCharsetUTF8)
	c.Response().WriteHeader(http.StatusOK)
	return checkoutPageTmpl.Execute(c.Response(), order)
}

func mapRazorpayError(err error) error {
	switch {
	case errors.Is(err, auth.ErrForbidden):
		return echo.NewHTTPError(http.StatusForbidden, err.Error())
	case errors.Is(err, ErrInvalidSignature):
		return echo.NewHTTPError(http.StatusUnauthorized, err.Error())
	case errors.Is(err, ErrOrderNotFound), errors.Is(err, accounts.ErrAccountNotFound):
		return echo.NewHTTPError(http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNotConfigured), errors.Is(err, ErrLiveKeyBlocked):
		return echo.NewHTTPError(http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrOrderAmountMismach),
		errors.Is(err, ErrPaymentNotSuccess),
		errors.Is(err, ledger.ErrInvalidAmount),
		errors.Is(err, ledger.ErrCurrencyMismatch),
		errors.Is(err, ledger.ErrAccountNotActive):
		return echo.NewHTTPError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, ErrRazorpayAPIError):
		return echo.NewHTTPError(http.StatusBadGateway, err.Error())
	default:
		return echo.NewHTTPError(http.StatusInternalServerError, "internal server error")
	}
}
