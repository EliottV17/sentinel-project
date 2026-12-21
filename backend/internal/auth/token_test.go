package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "unit-test-secret"

func payload(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q is not a JWS compact string", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return claims
}

func TestSignProducesHS256WithSubIatExp(t *testing.T) {
	now := time.Unix(1_800_000_000, 400_000_000)
	token, err := Sign(testSecret, "user@example.com", false, 30*time.Minute, now)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	header, _ := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[0])
	if !strings.Contains(string(header), `"alg":"HS256"`) {
		t.Fatalf("header = %s, want HS256", header)
	}
	claims := payload(t, token)
	if claims["sub"] != "user@example.com" || claims["iat"] != float64(1_800_000_000) ||
		claims["exp"] != float64(1_800_000_000+30*60) {
		t.Fatalf("claims = %v", claims)
	}
	if _, ok := claims["is_demo"]; ok {
		t.Fatalf("non-demo token carries is_demo: %v", claims)
	}
}

func TestSignDemoAddsIsDemo(t *testing.T) {
	token, err := Sign(testSecret, "demo@sentinel.dev", true, 15*time.Minute, time.Now())
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if claims := payload(t, token); claims["is_demo"] != true {
		t.Fatalf("claims = %v, want is_demo true", claims)
	}
}

func TestVerifyRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token, _ := Sign(testSecret, "user@example.com", true, time.Minute, now)
	claims, err := Verify(testSecret, token, now.Add(59*time.Second))
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Subject != "user@example.com" || !claims.IsDemo || !claims.IssuedAt.Equal(now) ||
		!claims.ExpiresAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestVerifyRejectsExpired(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	token, _ := Sign(testSecret, "user@example.com", false, time.Minute, now)
	if _, err := Verify(testSecret, token, now.Add(time.Minute)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken at exp", err)
	}
}

func TestVerifyRejectsWrongSecretAndGarbage(t *testing.T) {
	now := time.Now()
	token, _ := Sign(testSecret, "user@example.com", false, time.Minute, now)
	for _, bad := range []struct{ secret, token string }{
		{"other-secret", token},
		{testSecret, "not-a-token"},
		{testSecret, ""},
		{testSecret, token + "x"},
	} {
		if _, err := Verify(bad.secret, bad.token, now); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("Verify(%q, %q) err = %v, want ErrInvalidToken", bad.secret, bad.token, err)
		}
	}
}

func TestVerifyRejectsOtherAlgorithms(t *testing.T) {
	now := time.Now()
	claims := jwt.MapClaims{"sub": "user@example.com", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
	for _, method := range []jwt.SigningMethod{jwt.SigningMethodHS384, jwt.SigningMethodHS512} {
		token, err := jwt.NewWithClaims(method, claims).SignedString([]byte(testSecret))
		if err != nil {
			t.Fatalf("sign %s: %v", method.Alg(), err)
		}
		if _, err := Verify(testSecret, token, now); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("%s token accepted: err = %v", method.Alg(), err)
		}
	}
	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("sign none: %v", err)
	}
	if _, err := Verify(testSecret, none, now); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("alg none accepted: err = %v", err)
	}
}

func TestVerifyAllowsMissingSubject(t *testing.T) {
	// The JWT middleware, not Verify, turns a missing sub into "Could not validate credentials".
	now := time.Now()
	token, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"exp": now.Add(time.Hour).Unix()}).
		SignedString([]byte(testSecret))
	claims, err := Verify(testSecret, token, now)
	if err != nil || claims.Subject != "" {
		t.Fatalf("claims = %+v, err = %v; want empty subject without error", claims, err)
	}
}
