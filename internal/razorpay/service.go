package razorpay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kartik/financial-infrastructure/internal/accounts"
	"github.com/kartik/financial-infrastructure/internal/audit"
	"github.com/kartik/financial-infrastructure/internal/auth"
	"github.com/kartik/financial-infrastructure/internal/db"
	"github.com/kartik/financial-infrastructure/internal/db/sqlcdb"
	"github.com/kartik/financial-infrastructure/internal/ledger"
)

var (
	ErrOrderNotFound     = errors.New("razorpay order not found")
	ErrPaymentNotSuccess = errors.New("razorpay payment is not captured or authorized")
)

// CreateDepositRequest defines the request to start a Razorpay Test Mode wallet top-up.
type CreateDepositRequest struct {
	TargetAccountID uuid.UUID `json:"target_account_id"`
	AmountMinor     int64     `json:"amount_minor"`
	Currency        string    `json:"currency"`
}

// DepositOrderResponse contains the created Razorpay Order metadata for Checkout.
type DepositOrderResponse struct {
	ID              uuid.UUID `json:"id"`
	RazorpayOrderID string    `json:"razorpay_order_id"`
	KeyID           string    `json:"key_id"`
	TargetAccountID uuid.UUID `json:"target_account_id"`
	AmountMinor     int64     `json:"amount_minor"`
	Currency        string    `json:"currency"`
	Receipt         string    `json:"receipt"`
	Status          string    `json:"status"`
	CheckoutPath    string    `json:"checkout_path"`
	CreatedAt       time.Time `json:"created_at"`
}

// VerifyPaymentRequest carries the client-side Razorpay Checkout completion fields.
type VerifyPaymentRequest struct {
	RazorpayOrderID   string `json:"razorpay_order_id"`
	RazorpayPaymentID string `json:"razorpay_payment_id"`
	RazorpaySignature string `json:"razorpay_signature"`
}

// SettleResult summarizes an idempotent Razorpay funding settlement into the ledger.
type SettleResult struct {
	RazorpayOrderID   string                `json:"razorpay_order_id"`
	RazorpayPaymentID string                `json:"razorpay_payment_id"`
	FundingTransferID uuid.UUID             `json:"funding_transfer_id"`
	AlreadySettled    bool                  `json:"already_settled"`
	Status            string                `json:"status"`
	Balance           ledger.BalanceSummary `json:"balance"`
}

// Service bridges Razorpay Test Mode orders/webhooks with double-entry ledger funding.
type Service struct {
	apiPool    *pgxpool.Pool
	ledgerPool *pgxpool.Pool
	client     *Client
	accounts   *accounts.Repository
	ledger     *ledger.Service
	audit      *audit.Repository
}

// NewService creates a razorpay Service.
func NewService(
	apiPool *pgxpool.Pool,
	ledgerPool *pgxpool.Pool,
	client *Client,
	accRepo *accounts.Repository,
	ledgerSvc *ledger.Service,
	auditRepo *audit.Repository,
) *Service {
	return &Service{
		apiPool:    apiPool,
		ledgerPool: ledgerPool,
		client:     client,
		accounts:   accRepo,
		ledger:     ledgerSvc,
		audit:      auditRepo,
	}
}

// CreateDepositOrder creates a Razorpay Order outside any DB transaction, then persists it.
func (s *Service) CreateDepositOrder(ctx context.Context, actor auth.Actor, req CreateDepositRequest) (DepositOrderResponse, error) {
	if req.AmountMinor <= 0 {
		return DepositOrderResponse{}, ledger.ErrInvalidAmount
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "INR"
	}
	if len(currency) != 3 {
		return DepositOrderResponse{}, ledger.ErrCurrencyMismatch
	}

	acc, err := s.accounts.GetByID(ctx, sqlcdb.New(s.apiPool), req.TargetAccountID)
	if err != nil {
		return DepositOrderResponse{}, err
	}
	if !auth.CanOperateAccount(actor, db.FromPGUUID(acc.OwnerID)) {
		return DepositOrderResponse{}, auth.ErrForbidden
	}
	if acc.Status != "active" {
		return DepositOrderResponse{}, ledger.ErrAccountNotActive
	}
	if acc.Currency != currency {
		return DepositOrderResponse{}, ledger.ErrCurrencyMismatch
	}

	localID := uuid.New()
	receipt := "rcpt_" + localID.String()[:12]

	// External HTTP call happens strictly before opening a DB write transaction.
	rzpOrder, err := s.client.CreateOrder(ctx, CreateOrderInput{
		AmountMinor: req.AmountMinor,
		Currency:    currency,
		Receipt:     receipt,
		Notes: map[string]string{
			"target_account_id": req.TargetAccountID.String(),
			"actor_id":          actor.UserID.String(),
		},
	})
	if err != nil {
		return DepositOrderResponse{}, err
	}

	var saved sqlcdb.RazorpayOrder
	err = db.WithTx(ctx, s.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		row, dbErr := q.CreateRazorpayOrder(ctx, sqlcdb.CreateRazorpayOrderParams{
			ID:              localID,
			RazorpayOrderID: rzpOrder.ID,
			TargetAccountID: req.TargetAccountID,
			AmountMinor:     req.AmountMinor,
			Currency:        currency,
			Receipt:         receipt,
			CreatedBy:       actor.UserID,
		})
		if dbErr != nil {
			return fmt.Errorf("persist razorpay order: %w", dbErr)
		}
		if err := s.audit.Record(ctx, q, "razorpay_order", row.ID, "razorpay.order_created", &actor.UserID, actor.PrimaryRole(), map[string]any{
			"razorpay_order_id": rzpOrder.ID,
			"target_account_id": req.TargetAccountID,
			"amount_minor":      req.AmountMinor,
			"currency":          currency,
		}); err != nil {
			return err
		}
		saved = row
		return nil
	})
	if err != nil {
		return DepositOrderResponse{}, err
	}

	return DepositOrderResponse{
		ID:              saved.ID,
		RazorpayOrderID: saved.RazorpayOrderID,
		KeyID:           s.client.KeyID(),
		TargetAccountID: saved.TargetAccountID,
		AmountMinor:     saved.AmountMinor,
		Currency:        saved.Currency,
		Receipt:         saved.Receipt,
		Status:          saved.Status,
		CheckoutPath:    "/pay/" + saved.RazorpayOrderID,
		CreatedAt:       saved.CreatedAt,
	}, nil
}

// GetOrder retrieves public metadata for a Razorpay order (used by status endpoint and Checkout UI).
func (s *Service) GetOrder(ctx context.Context, orderID string) (DepositOrderResponse, error) {
	row, err := sqlcdb.New(s.apiPool).GetRazorpayOrderByRzpID(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return DepositOrderResponse{}, ErrOrderNotFound
		}
		return DepositOrderResponse{}, err
	}
	return DepositOrderResponse{
		ID:              row.ID,
		RazorpayOrderID: row.RazorpayOrderID,
		KeyID:           s.client.KeyID(),
		TargetAccountID: row.TargetAccountID,
		AmountMinor:     row.AmountMinor,
		Currency:        row.Currency,
		Receipt:         row.Receipt,
		Status:          row.Status,
		CheckoutPath:    "/pay/" + row.RazorpayOrderID,
		CreatedAt:       row.CreatedAt,
	}, nil
}

// VerifyAndCaptureCheckout validates Checkout's HMAC signature, fetches payment status from Razorpay API,
// and idempotently settles the funds into the double-entry ledger.
func (s *Service) VerifyAndCaptureCheckout(ctx context.Context, actor *auth.Actor, req VerifyPaymentRequest) (SettleResult, error) {
	if err := s.client.VerifyPaymentSignature(req.RazorpayOrderID, req.RazorpayPaymentID, req.RazorpaySignature); err != nil {
		return SettleResult{}, err
	}

	// Verify authoritative payment state from Razorpay API outside DB transaction.
	pmt, err := s.client.FetchPayment(ctx, req.RazorpayPaymentID)
	if err != nil {
		return SettleResult{}, err
	}
	if pmt.OrderID != "" && pmt.OrderID != req.RazorpayOrderID {
		return SettleResult{}, ErrOrderAmountMismach
	}
	if pmt.Status != "captured" && pmt.Status != "authorized" {
		return SettleResult{}, fmt.Errorf("%w: status=%s", ErrPaymentNotSuccess, pmt.Status)
	}

	var actorID *uuid.UUID
	actorRole := "razorpay-checkout"
	if actor != nil {
		id := actor.UserID
		actorID = &id
		actorRole = actor.PrimaryRole()
	}

	return s.SettleOrderFunding(ctx, req.RazorpayOrderID, req.RazorpayPaymentID, pmt.Amount, pmt.Currency, actorID, actorRole)
}

type webhookEnvelope struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity PaymentResponse `json:"entity"`
		} `json:"payment"`
		Order struct {
			Entity OrderResponse `json:"entity"`
		} `json:"order"`
	} `json:"payload"`
}

// ProcessWebhook verifies X-Razorpay-Signature, deduplicates event_id, and settles captured payments.
func (s *Service) ProcessWebhook(ctx context.Context, eventID, sigHeader string, rawBody []byte) (map[string]any, error) {
	if err := s.client.VerifyWebhookSignature(rawBody, sigHeader); err != nil {
		return nil, err
	}

	var env webhookEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return nil, fmt.Errorf("unmarshal razorpay webhook: %w", err)
	}

	if eventID == "" {
		eventID = "rzp_" + env.Event + "_" + env.Payload.Payment.Entity.ID
	}

	duplicate := false
	err := db.WithTx(ctx, s.apiPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)
		pmt := env.Payload.Payment.Entity
		_, insErr := q.InsertProviderEvent(ctx, sqlcdb.InsertProviderEventParams{
			EventID:           eventID,
			ProviderReference: db.ToPGText(pmt.ID),
			Status:            env.Event,
			AmountMinor:       pgtype.Int8{Int64: pmt.Amount, Valid: pmt.Amount > 0},
			Currency:          db.ToPGText(pmt.Currency),
			EventSeq:          1,
			Payload:           rawBody,
			ProcessingStatus:  "accepted",
		})
		if errors.Is(insErr, pgx.ErrNoRows) {
			duplicate = true
			return nil
		}
		return insErr
	})
	if err != nil {
		return nil, err
	}

	if duplicate {
		return map[string]any{"event_id": eventID, "duplicate": true, "event": env.Event}, nil
	}

	if env.Event == "payment.captured" || env.Event == "order.paid" {
		pmt := env.Payload.Payment.Entity
		orderID := pmt.OrderID
		if orderID == "" {
			orderID = env.Payload.Order.Entity.ID
		}
		if orderID != "" && pmt.ID != "" {
			res, err := s.SettleOrderFunding(ctx, orderID, pmt.ID, pmt.Amount, pmt.Currency, nil, "razorpay-webhook")
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"event_id":            eventID,
				"duplicate":           false,
				"event":               env.Event,
				"funding_transfer_id": res.FundingTransferID,
				"already_settled":     res.AlreadySettled,
			}, nil
		}
	}

	return map[string]any{"event_id": eventID, "duplicate": false, "event": env.Event, "ignored": true}, nil
}

// SettleOrderFunding atomically locks razorpay_orders (FOR UPDATE) and credits the target account once.
func (s *Service) SettleOrderFunding(
	ctx context.Context,
	orderID string,
	paymentID string,
	paidAmount int64,
	paidCurrency string,
	actorID *uuid.UUID,
	actorRole string,
) (SettleResult, error) {
	currency := strings.ToUpper(strings.TrimSpace(paidCurrency))
	providerAccountID, err := s.ledger.EnsureProviderSettlementAccount(ctx, currency)
	if err != nil {
		return SettleResult{}, fmt.Errorf("ensure provider settlement account: %w", err)
	}

	var result SettleResult
	err = db.WithTx(ctx, s.ledgerPool, func(tx pgx.Tx) error {
		q := sqlcdb.New(tx)

		order, err := q.LockRazorpayOrderByRzpID(ctx, orderID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOrderNotFound
			}
			return err
		}

		if order.Status == "paid" {
			targetAcc, err := q.GetAccountByID(ctx, order.TargetAccountID)
			if err != nil {
				return err
			}
			bal, err := s.ledger.DeriveBalanceInTx(ctx, q, targetAcc)
			if err != nil {
				return err
			}
			var existingTransferID uuid.UUID
			if order.FundingTransferID.Valid {
				existingTransferID = uuid.UUID(order.FundingTransferID.Bytes)
			}
			result = SettleResult{
				RazorpayOrderID:   order.RazorpayOrderID,
				RazorpayPaymentID: order.RazorpayPaymentID.String,
				FundingTransferID: existingTransferID,
				AlreadySettled:    true,
				Status:            order.Status,
				Balance:           bal,
			}
			return nil
		}

		if paidAmount != order.AmountMinor || currency != order.Currency {
			return fmt.Errorf("%w: expected %d %s, got %d %s", ErrOrderAmountMismach, order.AmountMinor, order.Currency, paidAmount, currency)
		}

		var fundActor uuid.UUID
		if actorID != nil {
			fundActor = *actorID
		} else {
			fundActor = order.CreatedBy
		}

		fundRes, err := s.ledger.FundAccountInTx(ctx, q, providerAccountID, ledger.FundRequest{
			TargetAccountID:   order.TargetAccountID,
			AmountMinor:       order.AmountMinor,
			Currency:          order.Currency,
			ProviderReference: paymentID,
			ActorID:           fundActor,
			ActorRole:         actorRole,
		})
		if err != nil {
			return err
		}

		updated, err := q.MarkRazorpayOrderPaid(ctx, sqlcdb.MarkRazorpayOrderPaidParams{
			ID:                order.ID,
			RazorpayPaymentID: db.ToPGText(paymentID),
			FundingTransferID: db.UUIDToPG(fundRes.TransferID),
		})
		if err != nil {
			return fmt.Errorf("mark razorpay order paid: %w", err)
		}

		result = SettleResult{
			RazorpayOrderID:   updated.RazorpayOrderID,
			RazorpayPaymentID: paymentID,
			FundingTransferID: fundRes.TransferID,
			AlreadySettled:    false,
			Status:            updated.Status,
			Balance:           fundRes.Balance,
		}
		return nil
	})
	if err != nil {
		return SettleResult{}, err
	}

	return result, nil
}
