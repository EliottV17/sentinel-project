package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hashes produced by node argon2 0.41.1 in sentinel-api (its defaults):
//
//	node -e "require('argon2').hash('DemoPassword123!').then(console.log)"
//	node -e "const a=require('argon2');a.hash('DemoPassword123!',{type:a.argon2i}).then(console.log)"
const (
	nodeArgon2idHash = "$argon2id$v=19$m=65536,t=3,p=4$fp4DW5yWy3LFRMYgZpdZRw$JknlfAVnl7n/9B9itq3z0HGAv5ltzYJcqKOhdhjb5h8"
	nodeArgon2iHash  = "$argon2i$v=19$m=65536,t=3,p=4$KQLq5d5hwIDigNfGKAxj9g$i2a+3PTleyFDt4IJPMTF2sgSzdcCNKRMS5ugFfbUntM"
	nodePassword     = "DemoPassword123!"
)

func TestVerifyPasswordAcceptsNodeArgon2Hashes(t *testing.T) {
	for _, hash := range []string{nodeArgon2idHash, nodeArgon2iHash} {
		if !VerifyPassword(hash, nodePassword) {
			t.Errorf("VerifyPassword(%q, correct password) = false, want true", hash)
		}
		if VerifyPassword(hash, "WrongPassword123") {
			t.Errorf("VerifyPassword(%q, wrong password) = true, want false", hash)
		}
		if VerifyPassword(hash, "") {
			t.Errorf("VerifyPassword(%q, empty password) = true, want false", hash)
		}
	}
}

var phcPattern = regexp.MustCompile(`^\$argon2id\$v=19\$m=65536,t=3,p=4\$([A-Za-z0-9+/]+)\$([A-Za-z0-9+/]+)$`)

func TestHashPasswordUsesNodeArgon2Defaults(t *testing.T) {
	hash, err := HashPassword("Password123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	parts := phcPattern.FindStringSubmatch(hash)
	if parts == nil {
		t.Fatalf("hash %q is not an argon2id PHC string with m=65536,t=3,p=4", hash)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil || len(salt) != 16 {
		t.Fatalf("salt %q: %d bytes, err %v; want 16 bytes", parts[1], len(salt), err)
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(key) != 32 {
		t.Fatalf("hash %q: %d bytes, err %v; want 32 bytes", parts[2], len(key), err)
	}
	if !VerifyPassword(hash, "Password123") {
		t.Fatal("VerifyPassword(own hash, correct password) = false")
	}
	if VerifyPassword(hash, "Password124") {
		t.Fatal("VerifyPassword(own hash, wrong password) = true")
	}
	other, err := HashPassword("Password123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if other == hash {
		t.Fatal("two hashes of the same password are equal; the salt must be random")
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	valid := strings.Split(nodeArgon2idHash, "$")
	join := func(parts ...string) string { return strings.Join(parts, "$") }
	cases := map[string]string{
		"empty":                     "",
		"status seed sentinel":      "STATUS_SEED_DISABLED_PASSWORD_SENTINEL",
		"bare prefix":               "$argon2id$unchanged-ordinary-password",
		"plain text":                "not-a-valid-hash",
		"bcrypt":                    "$2b$10$abcdefghijklmnopqrstuuJ0123456789abcdefghijklmnopqrstu",
		"argon2d unsupported":       join("", "argon2d", valid[2], valid[3], valid[4], valid[5]),
		"unknown variant":           join("", "argon2x", valid[2], valid[3], valid[4], valid[5]),
		"wrong version":             join("", "argon2id", "v=16", valid[3], valid[4], valid[5]),
		"missing version":           join("", "argon2id", valid[3], valid[4], valid[5]),
		"bad params":                join("", "argon2id", valid[2], "m=abc,t=3,p=4", valid[4], valid[5]),
		"missing param":             join("", "argon2id", valid[2], "m=65536,t=3", valid[4], valid[5]),
		"zero time":                 join("", "argon2id", valid[2], "m=65536,t=0,p=4", valid[4], valid[5]),
		"zero parallelism":          join("", "argon2id", valid[2], "m=65536,t=3,p=0", valid[4], valid[5]),
		"memory below 8p":           join("", "argon2id", valid[2], "m=8,t=3,p=4", valid[4], valid[5]),
		"huge memory":               join("", "argon2id", valid[2], "m=4294967295,t=3,p=4", valid[4], valid[5]),
		"huge time":                 join("", "argon2id", valid[2], "m=65536,t=4294967295,p=4", valid[4], valid[5]),
		"negative memory":           join("", "argon2id", valid[2], "m=-1,t=3,p=4", valid[4], valid[5]),
		"bad salt base64":           join("", "argon2id", valid[2], valid[3], "!!!", valid[5]),
		"bad hash base64":           join("", "argon2id", valid[2], valid[3], valid[4], "!!!"),
		"empty hash":                join("", "argon2id", valid[2], valid[3], valid[4], ""),
		"short salt":                join("", "argon2id", valid[2], valid[3], "AAAA", valid[5]),
		"trailing field":            nodeArgon2idHash + "$extra",
		"truncated":                 nodeArgon2idHash[:40],
		"tampered hash":             nodeArgon2idHash[:len(nodeArgon2idHash)-2] + "AA",
		"no leading dollar":         strings.TrimPrefix(nodeArgon2idHash, "$"),
		"duplicate params":          join("", "argon2id", valid[2], "m=65536,m=65536,t=3,p=4", valid[4], valid[5]),
		"unknown param":             join("", "argon2id", valid[2], "m=65536,t=3,p=4,x=1", valid[4], valid[5]),
		"padded salt (not PHC b64)": join("", "argon2id", valid[2], valid[3], valid[4]+"==", valid[5]),
	}
	for name, hash := range cases {
		t.Run(name, func(t *testing.T) {
			if VerifyPassword(hash, nodePassword) {
				t.Fatalf("VerifyPassword(%q) = true, want false", hash)
			}
		})
	}
}

func TestPasswordContextVariantsReturnContextErrorWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	hash, err := HashPasswordContext(ctx, nodePassword)
	if hash != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("HashPasswordContext(cancelled) = %q, %v; want \"\", context.Canceled", hash, err)
	}
	ok, err := VerifyPasswordContext(ctx, nodeArgon2idHash, nodePassword)
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("VerifyPasswordContext(cancelled) = %v, %v; want false, context.Canceled", ok, err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("cancelled calls took %v; they must not derive a key", elapsed)
	}
}

func TestVerifyPasswordContextMatchesVerifyPassword(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		hash, password string
		want           bool
	}{
		{nodeArgon2idHash, nodePassword, true},
		{nodeArgon2iHash, nodePassword, true},
		{nodeArgon2idHash, "WrongPassword123", false},
		{"not-a-valid-hash", nodePassword, false},
	} {
		ok, err := VerifyPasswordContext(ctx, tc.hash, tc.password)
		if ok != tc.want || err != nil {
			t.Errorf("VerifyPasswordContext(%q, %q) = %v, %v; want %v, nil", tc.hash, tc.password, ok, err, tc.want)
		}
	}
	hash, err := HashPasswordContext(ctx, "Password123")
	if err != nil || !phcPattern.MatchString(hash) || !VerifyPassword(hash, "Password123") {
		t.Fatalf("HashPasswordContext = %q, %v; want a verifiable node-default PHC string", hash, err)
	}
}

// blockingDeriveKey replaces deriveKey for the test: every derivation counts itself in
// flight and waits for release, so the test can observe the concurrency bound.
type blockingDeriveKey struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	entered  chan struct{}
	release  chan struct{}
}

func installBlockingDeriveKey(t *testing.T) *blockingDeriveKey {
	t.Helper()
	b := &blockingDeriveKey{entered: make(chan struct{}, 1000), release: make(chan struct{})}
	original := deriveKey
	deriveKey = func(argon2id bool, password, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte {
		b.mu.Lock()
		b.inFlight++
		if b.inFlight > b.peak {
			b.peak = b.inFlight
		}
		b.mu.Unlock()
		b.entered <- struct{}{}
		<-b.release
		b.mu.Lock()
		b.inFlight--
		b.mu.Unlock()
		return make([]byte, keyLen)
	}
	t.Cleanup(func() { deriveKey = original })
	return b
}

func TestPasswordHashingConcurrencyIsBounded(t *testing.T) {
	if maxConcurrentHashes < 1 {
		t.Fatalf("maxConcurrentHashes = %d, want at least 1", maxConcurrentHashes)
	}
	b := installBlockingDeriveKey(t)
	callers := 3 * maxConcurrentHashes
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func(i int) {
			var err error
			if i%2 == 0 {
				_, err = HashPasswordContext(context.Background(), nodePassword)
			} else {
				_, err = VerifyPasswordContext(context.Background(), nodeArgon2idHash, nodePassword)
			}
			errs <- err
		}(i)
	}
	for i := 0; i < maxConcurrentHashes; i++ {
		select {
		case <-b.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d derivations started", i, maxConcurrentHashes)
		}
	}
	// Every slot is taken: no further caller may start a derivation.
	select {
	case <-b.entered:
		t.Fatalf("derivation %d started while %d were in flight", maxConcurrentHashes+1, maxConcurrentHashes)
	case <-time.After(100 * time.Millisecond):
	}

	// A waiting caller whose context ends gives up promptly with the context error.
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := VerifyPasswordContext(ctx, nodeArgon2idHash, nodePassword)
		waiting <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting VerifyPasswordContext after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting VerifyPasswordContext did not return after its context was cancelled")
	}

	close(b.release)
	for i := 0; i < callers; i++ {
		select {
		case err := <-errs:
			if err != nil {
				t.Fatalf("caller error = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d callers finished", i, callers)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.peak != maxConcurrentHashes {
		t.Fatalf("peak concurrent derivations = %d, want %d", b.peak, maxConcurrentHashes)
	}
}

func TestPasswordWithoutContextIsBoundedToo(t *testing.T) {
	b := installBlockingDeriveKey(t)
	done := make(chan struct{}, maxConcurrentHashes+1)
	for i := 0; i <= maxConcurrentHashes; i++ {
		go func() {
			VerifyPassword(nodeArgon2idHash, nodePassword)
			done <- struct{}{}
		}()
	}
	for i := 0; i < maxConcurrentHashes; i++ {
		select {
		case <-b.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d derivations started", i)
		}
	}
	select {
	case <-b.entered:
		t.Fatal("VerifyPassword exceeded the concurrency bound")
	case <-time.After(100 * time.Millisecond):
	}
	close(b.release)
	for i := 0; i <= maxConcurrentHashes; i++ {
		<-done
	}
}
