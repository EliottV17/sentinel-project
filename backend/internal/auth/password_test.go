package auth

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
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
