package provider

import (
	"errors"
	"strconv"
	"testing"
	"time"
)

func TestVerifyWebhookSignature(t *testing.T) {
	secret := "test-webhook-secret"
	now := time.Unix(1_700_000_000, 0).UTC()
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"event_id":"evt_1","status":"settled"}`)
	sig := ComputeSignature(secret, ts, body)

	if err := VerifyWebhookSignature(secret, ts, sig, body, 5*time.Minute, now); err != nil {
		t.Fatalf("expected valid signature, got %v", err)
	}

	if err := VerifyWebhookSignature(secret, ts, "sha256="+sig, body, 5*time.Minute, now); err != nil {
		t.Fatalf("expected sha256= prefixed signature to pass, got %v", err)
	}

	if err := VerifyWebhookSignature(secret, ts, "deadbeef", body, 5*time.Minute, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	oldTS := strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)
	oldSig := ComputeSignature(secret, oldTS, body)
	if err := VerifyWebhookSignature(secret, oldTS, oldSig, body, 5*time.Minute, now); !errors.Is(err, ErrTimestampOutWindow) {
		t.Fatalf("expected ErrTimestampOutWindow, got %v", err)
	}
}

func TestStatusRank(t *testing.T) {
	if StatusRank("processing") >= StatusRank("settled") {
		t.Fatalf("expected settled rank > processing rank")
	}
}
