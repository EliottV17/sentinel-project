// Package auth signs and verifies the API access tokens (HS256 JWT).
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ErrInvalidToken is returned by Verify for any malformed, wrongly signed or expired token.
var ErrInvalidToken = errors.New("invalid token")

// Claims are the verified token claims. Subject is the user's email; IsDemo mirrors the
// optional is_demo claim (the database row, not this flag, decides demo limits).
type Claims struct {
	Subject   string
	IsDemo    bool
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// tokenClaims keeps the NestJS payload layout: {sub, is_demo?, iat, exp}.
type tokenClaims struct {
	Sub    string           `json:"sub,omitempty"`
	IsDemo bool             `json:"is_demo,omitempty"`
	Iat    *jwt.NumericDate `json:"iat,omitempty"`
	Exp    *jwt.NumericDate `json:"exp,omitempty"`
	Nbf    *jwt.NumericDate `json:"nbf,omitempty"`
}

func (c tokenClaims) GetExpirationTime() (*jwt.NumericDate, error) { return c.Exp, nil }
func (c tokenClaims) GetIssuedAt() (*jwt.NumericDate, error)       { return c.Iat, nil }
func (c tokenClaims) GetNotBefore() (*jwt.NumericDate, error)      { return c.Nbf, nil }
func (c tokenClaims) GetIssuer() (string, error)                   { return "", nil }
func (c tokenClaims) GetSubject() (string, error)                  { return c.Sub, nil }
func (c tokenClaims) GetAudience() (jwt.ClaimStrings, error)       { return nil, nil }

// Sign returns an HS256 token with sub, iat (now, whole seconds) and exp (iat + ttl), plus
// is_demo: true for demo users, like jsonwebtoken's sign with expiresIn.
func Sign(secret, subject string, isDemo bool, ttl time.Duration, now time.Time) (string, error) {
	issued := now.Truncate(time.Second)
	claims := tokenClaims{
		Sub:    subject,
		IsDemo: isDemo,
		Iat:    jwt.NewNumericDate(issued),
		Exp:    jwt.NewNumericDate(issued.Add(ttl)),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}
	return token, nil
}

// Verify checks an HS256 token signed with secret at time now. Only HS256 is accepted and
// exp is enforced (a token is expired from its exp second on).
func Verify(secret, token string, now time.Time) (Claims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	var claims tokenClaims
	_, err := parser.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return []byte(secret), nil
	})
	if err != nil {
		return Claims{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	result := Claims{Subject: claims.Sub, IsDemo: claims.IsDemo}
	if claims.Iat != nil {
		result.IssuedAt = claims.Iat.Time
	}
	if claims.Exp != nil {
		result.ExpiresAt = claims.Exp.Time
	}
	return result, nil
}
