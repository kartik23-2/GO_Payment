package provider

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Client communicates with the external/simulated payment provider over HTTP.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient constructs a provider HTTP Client.
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// FetchSettlementsCSV downloads and parses the settlement CSV from the simulated provider.
func (c *Client) FetchSettlementsCSV(ctx context.Context) ([]SettlementRow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/simulate/settlements?format=csv", nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch provider settlements: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider settlements returned HTTP %d", resp.StatusCode)
	}

	return ParseSettlementsCSV(resp.Body)
}

// FetchSettlementsJSON downloads settlements in JSON format from the simulated provider.
func (c *Client) FetchSettlementsJSON(ctx context.Context) ([]SettlementRow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/simulate/settlements", nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch provider settlements json: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider settlements returned HTTP %d", resp.StatusCode)
	}

	var rows []SettlementRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, fmt.Errorf("decode settlements json: %w", err)
	}
	return rows, nil
}

// ParseSettlementsCSV parses provider_reference,transfer_id,amount_minor,currency,status rows.
func ParseSettlementsCSV(r io.Reader) ([]SettlementRow, error) {
	cr := csv.NewReader(r)
	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse settlements csv: %w", err)
	}

	rows := make([]SettlementRow, 0, len(records))
	for i, rec := range records {
		if i == 0 && len(rec) >= 1 && rec[0] == "provider_reference" {
			continue
		}
		if len(rec) < 5 {
			return nil, fmt.Errorf("csv row %d: expected 5 columns, got %d", i+1, len(rec))
		}
		tid, err := uuid.Parse(rec[1])
		if err != nil {
			return nil, fmt.Errorf("csv row %d: invalid transfer_id %q: %w", i+1, rec[1], err)
		}
		amt, err := strconv.ParseInt(rec[2], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("csv row %d: invalid amount_minor %q: %w", i+1, rec[2], err)
		}
		rows = append(rows, SettlementRow{
			ProviderReference: rec[0],
			TransferID:        tid,
			AmountMinor:       amt,
			Currency:          rec[3],
			Status:            rec[4],
		})
	}
	return rows, nil
}
