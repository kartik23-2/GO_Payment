package auth

import (
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

const actorContextKey = "authenticated_actor"

// JWTConfig configures strict JWT signature and claim verification.
type JWTConfig struct {
	Secret   string
	Issuer   string
	Audience string
}

// Middleware validates Bearer JWTs using explicit algorithm, issuer, audience, and expiration checks.
func Middleware(cfg JWTConfig) echo.MiddlewareFunc {
	keyFunc := func(token *jwt.Token) (any, error) {
		return []byte(cfg.Secret), nil
	}

	parserOpts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithAudience(cfg.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	}

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			header := c.Request().Header.Get("Authorization")
			if header == "" {
				return echo.NewHTTPError(http.StatusUnauthorized, "missing authorization header")
			}

			const prefix = "Bearer "
			if !strings.HasPrefix(header, prefix) {
				return echo.NewHTTPError(http.StatusUnauthorized, "invalid authorization scheme")
			}

			rawToken := strings.TrimSpace(strings.TrimPrefix(header, prefix))
			if rawToken == "" {
				return echo.NewHTTPError(http.StatusUnauthorized, "empty bearer token")
			}

			var claims Claims
			token, err := jwt.ParseWithClaims(rawToken, &claims, keyFunc, parserOpts...)
			if err != nil || !token.Valid {
				return echo.NewHTTPError(http.StatusUnauthorized, "invalid or expired token")
			}

			userID, err := uuid.Parse(claims.Subject)
			if err != nil {
				return echo.NewHTTPError(http.StatusUnauthorized, "invalid subject identifier")
			}

			if len(claims.Roles) == 0 {
				return echo.NewHTTPError(http.StatusForbidden, "token missing required roles")
			}

			c.Set(actorContextKey, Actor{
				UserID: userID,
				Roles:  claims.Roles,
			})

			return next(c)
		}
	}
}

// RequireRoles restricts an endpoint to actors holding at least one allowed role.
func RequireRoles(roles ...string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			actor, ok := ActorFromContext(c)
			if !ok {
				return echo.NewHTTPError(http.StatusUnauthorized, "authentication required")
			}
			if !actor.HasAnyRole(roles...) {
				return echo.NewHTTPError(http.StatusForbidden, "insufficient role permissions")
			}
			return next(c)
		}
	}
}

// ActorFromContext retrieves the authenticated Actor from Echo's request context.
func ActorFromContext(c *echo.Context) (Actor, bool) {
	val := c.Get(actorContextKey)
	if val == nil {
		return Actor{}, false
	}
	actor, ok := val.(Actor)
	return actor, ok
}
