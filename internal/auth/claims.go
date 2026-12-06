package auth

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	RoleCustomer     = "customer"
	RoleMerchant     = "merchant"
	RoleReviewer     = "reviewer"
	RoleAdmin        = "admin"
	RoleSystemWorker = "system-worker"
)

// Claims defines the JWT claims expected by the financial API.
type Claims struct {
	Roles []string `json:"roles"`
	jwt.RegisteredClaims
}

// Actor represents an authenticated caller extracted from a verified JWT.
type Actor struct {
	UserID uuid.UUID
	Roles  []string
}

// HasRole reports whether the actor holds the given role.
func (a Actor) HasRole(role string) bool {
	for _, r := range a.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// HasAnyRole reports whether the actor holds at least one of the given roles.
func (a Actor) HasAnyRole(roles ...string) bool {
	for _, r := range roles {
		if a.HasRole(r) {
			return true
		}
	}
	return false
}

// PrimaryRole returns the highest-privilege role or the first assigned role.
func (a Actor) PrimaryRole() string {
	for _, preferred := range []string{RoleAdmin, RoleSystemWorker, RoleReviewer, RoleMerchant, RoleCustomer} {
		if a.HasRole(preferred) {
			return preferred
		}
	}
	if len(a.Roles) > 0 {
		return a.Roles[0]
	}
	return ""
}

// GenerateToken creates a signed HS256 JWT for testing and local development tools.
func GenerateToken(secret, issuer, audience string, userID uuid.UUID, roles []string, ttl time.Duration) (string, error) {
	now := time.Now().UTC()
	claims := Claims{
		Roles: roles,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			Issuer:    issuer,
			Audience:  jwt.ClaimStrings{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-5 * time.Second)),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			ID:        uuid.NewString(),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("sign jwt: %w", err)
	}
	return signed, nil
}
