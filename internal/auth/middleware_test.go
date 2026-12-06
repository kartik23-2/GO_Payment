package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

func TestJWTMiddlewareValidation(t *testing.T) {
	cfg := JWTConfig{
		Secret:   "test-secret-32-bytes-minimum-1234",
		Issuer:   "fin-iss",
		Audience: "fin-aud",
	}

	e := echo.New()
	e.Use(Middleware(cfg))
	e.GET("/protected", func(c *echo.Context) error {
		actor, ok := ActorFromContext(c)
		if !ok {
			return echo.NewHTTPError(http.StatusUnauthorized, "no actor")
		}
		return c.JSON(http.StatusOK, map[string]any{"user_id": actor.UserID})
	})

	uid := uuid.New()
	validTok, err := GenerateToken(cfg.Secret, cfg.Issuer, cfg.Audience, uid, []string{RoleCustomer}, time.Minute)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+validTok)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Wrong issuer must be rejected
	badIssTok, _ := GenerateToken(cfg.Secret, "wrong-iss", cfg.Audience, uid, []string{RoleCustomer}, time.Minute)
	req2 := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req2.Header.Set("Authorization", "Bearer "+badIssTok)
	rec2 := httptest.NewRecorder()
	e.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong issuer, got %d", rec2.Code)
	}

	// Expired token must be rejected
	expiredTok, _ := GenerateToken(cfg.Secret, cfg.Issuer, cfg.Audience, uid, []string{RoleCustomer}, -time.Minute)
	req3 := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req3.Header.Set("Authorization", "Bearer "+expiredTok)
	rec3 := httptest.NewRecorder()
	e.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired token, got %d", rec3.Code)
	}
}
