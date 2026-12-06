package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// SemanticEnvelope binds the request hash to HTTP method, route, API version, actor, and canonical body.
type SemanticEnvelope struct {
	Method  string `json:"method"`
	Route   string `json:"route"`
	Version string `json:"version"`
	ActorID string `json:"actor_id"`
	Body    any    `json:"body"`
}

// HashRequest computes a deterministic SHA-256 hex digest of the canonical request semantics.
func HashRequest(method, route, version, actorID string, body any) (string, error) {
	envelope := SemanticEnvelope{
		Method:  method,
		Route:   route,
		Version: version,
		ActorID: actorID,
		Body:    body,
	}

	payload, err := json.Marshal(envelope)
	if err != nil {
		return "", fmt.Errorf("marshal semantic request envelope: %w", err)
	}

	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), nil
}
