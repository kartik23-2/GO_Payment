package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	ErrMissingSignature   = errors.New("missing webhook signature headers")
	ErrTimestampOutWindow = errors.New("webhook timestamp outside allowed replay window")
	ErrInvalidSignature   = errors.New("invalid webhook HMAC signature")
)

// ComputeSignature calculates HMAC-SHA256(secret, timestamp + "." + rawBody) as lowercase hex.
func ComputeSignature(secret, timestamp string, rawBody []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature validates the timestamp replay window and constant-time HMAC signature.
func VerifyWebhookSignature(secret, timestampHeader, signatureHeader string, rawBody []byte, maxSkew time.Duration, now time.Time) error {
	if timestampHeader == "" || signatureHeader == "" {
		return ErrMissingSignature
	}

	tsUnix, err := strconv.ParseInt(strings.TrimSpace(timestampHeader), 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp", ErrTimestampOutWindow)
	}

	eventTime := time.Unix(tsUnix, 0).UTC()
	diff := now.UTC().Sub(eventTime)
	if diff < 0 {
		diff = -diff
	}
	if diff > maxSkew {
		return ErrTimestampOutWindow
	}

	sigHex := strings.TrimPrefix(strings.TrimSpace(signatureHeader), "sha256=")
	provided, err := hex.DecodeString(sigHex)
	if err != nil {
		return ErrInvalidSignature
	}

	expectedHex := ComputeSignature(secret, timestampHeader, rawBody)
	expected, err := hex.DecodeString(expectedHex)
	if err != nil {
		return ErrInvalidSignature
	}

	if !hmac.Equal(provided, expected) {
		return ErrInvalidSignature
	}

	return nil
}

// StatusRank maps provider settlement statuses to a monotonic progression rank
// so out-of-order webhooks cannot regress a settled transaction back to processing.
func StatusRank(status string) int {
	switch strings.ToLower(status) {
	case "initiated":
		return 1
	case "processing":
		return 2
	case "settled", "failed":
		return 3
	default:
		return 0
	}
}
