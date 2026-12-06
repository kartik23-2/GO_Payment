package provider

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

// FaultConfig controls simulated provider failure modes.
type FaultConfig struct {
	DuplicateWebhookProbability float64 `json:"duplicate_webhook_probability"`
	DropProbability             float64 `json:"drop_probability"`
	OutOfOrderProbability       float64 `json:"out_of_order_probability"`
	WrongAmountProbability      float64 `json:"wrong_amount_probability"`
	TimeoutProbability          float64 `json:"timeout_probability"`
	DelayMS                     int     `json:"delay_ms"`
}

// SettlementRow represents a provider settlement file entry.
type SettlementRow struct {
	ProviderReference string    `json:"provider_reference"`
	TransferID        uuid.UUID `json:"transfer_id"`
	AmountMinor       int64     `json:"amount_minor"`
	Currency          string    `json:"currency"`
	Status            string    `json:"status"`
}

// WebhookPayload represents a simulated provider webhook event.
type WebhookPayload struct {
	EventID           string    `json:"event_id"`
	ProviderReference string    `json:"provider_reference"`
	TransferID        uuid.UUID `json:"transfer_id"`
	Status            string    `json:"status"`
	AmountMinor       int64     `json:"amount_minor"`
	Currency          string    `json:"currency"`
	EventSeq          int       `json:"event_seq"`
}

// Simulator emulates an external payment provider with configurable chaos/fault injection.
type Simulator struct {
	mu            sync.RWMutex
	cfg           FaultConfig
	settlements   []SettlementRow
	webhookSecret string
	httpClient    *http.Client
}

// NewSimulator initializes a simulated payment provider.
func NewSimulator(webhookSecret string) *Simulator {
	return &Simulator{
		webhookSecret: webhookSecret,
		settlements:   make([]SettlementRow, 0),
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

// SetFaultConfig updates chaos parameters safely.
func (s *Simulator) SetFaultConfig(cfg FaultConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// GetFaultConfig returns the active chaos configuration.
func (s *Simulator) GetFaultConfig() FaultConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// AddSettlement appends a settlement row (used by simulated transfers or reconciliation tests).
func (s *Simulator) AddSettlement(row SettlementRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settlements = append(s.settlements, row)
}

// ReplaceSettlements replaces the settlement ledger in tests.
func (s *Simulator) ReplaceSettlements(rows []SettlementRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make([]SettlementRow, len(rows))
	copy(copied, rows)
	s.settlements = copied
}

// ListSettlements returns a snapshot of all settlement rows.
func (s *Simulator) ListSettlements() []SettlementRow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SettlementRow, len(s.settlements))
	copy(out, s.settlements)
	return out
}

// FormatSettlementsCSV serializes settlements into CSV matching the expected settlement file format.
func (s *Simulator) FormatSettlementsCSV() (string, error) {
	rows := s.ListSettlements()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"provider_reference", "transfer_id", "amount_minor", "currency", "status"}); err != nil {
		return "", err
	}
	for _, r := range rows {
		if err := w.Write([]string{
			r.ProviderReference,
			r.TransferID.String(),
			strconv.FormatInt(r.AmountMinor, 10),
			r.Currency,
			r.Status,
		}); err != nil {
			return "", err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// SubmitPayment simulates accepting a payment, storing a settlement row, and optionally delivering webhooks.
func (s *Simulator) SubmitPayment(ctx context.Context, transferID uuid.UUID, amountMinor int64, currency, webhookTarget string) (SettlementRow, error) {
	cfg := s.GetFaultConfig()

	if cfg.DelayMS > 0 {
		select {
		case <-ctx.Done():
			return SettlementRow{}, ctx.Err()
		case <-time.After(time.Duration(cfg.DelayMS) * time.Millisecond):
		}
	}

	if cfg.TimeoutProbability > 0 && rand.Float64() < cfg.TimeoutProbability {
		return SettlementRow{}, fmt.Errorf("simulated provider timeout")
	}

	reportedAmount := amountMinor
	if cfg.WrongAmountProbability > 0 && rand.Float64() < cfg.WrongAmountProbability {
		reportedAmount = amountMinor + 100
	}

	row := SettlementRow{
		ProviderReference: "p_" + uuid.NewString()[:8],
		TransferID:        transferID,
		AmountMinor:       reportedAmount,
		Currency:          currency,
		Status:            "settled",
	}
	s.AddSettlement(row)

	if webhookTarget != "" && (cfg.DropProbability == 0 || rand.Float64() >= cfg.DropProbability) {
		if err := s.deliverWebhooks(ctx, row, cfg, webhookTarget); err != nil {
			return row, err
		}
	}

	return row, nil
}

func (s *Simulator) deliverWebhooks(ctx context.Context, row SettlementRow, cfg FaultConfig, target string) error {
	events := []WebhookPayload{
		{
			EventID:           "evt_" + uuid.NewString(),
			ProviderReference: row.ProviderReference,
			TransferID:        row.TransferID,
			Status:            "processing",
			AmountMinor:       row.AmountMinor,
			Currency:          row.Currency,
			EventSeq:          1,
		},
		{
			EventID:           "evt_" + uuid.NewString(),
			ProviderReference: row.ProviderReference,
			TransferID:        row.TransferID,
			Status:            row.Status,
			AmountMinor:       row.AmountMinor,
			Currency:          row.Currency,
			EventSeq:          2,
		},
	}

	if cfg.OutOfOrderProbability > 0 && rand.Float64() < cfg.OutOfOrderProbability {
		events[0], events[1] = events[1], events[0]
	}

	for _, ev := range events {
		if err := s.sendSignedWebhook(ctx, target, ev); err != nil {
			return err
		}
		if cfg.DuplicateWebhookProbability > 0 && rand.Float64() < cfg.DuplicateWebhookProbability {
			if err := s.sendSignedWebhook(ctx, target, ev); err != nil {
				return err
			}
		}
	}

	return nil
}

func (s *Simulator) sendSignedWebhook(ctx context.Context, target string, ev WebhookPayload) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	sig := ComputeSignature(s.webhookSecret, ts, body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Provider-Event-Id", ev.EventID)
	req.Header.Set("X-Provider-Timestamp", ts)
	req.Header.Set("X-Provider-Signature", sig)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook target returned status %d", resp.StatusCode)
	}
	return nil
}
