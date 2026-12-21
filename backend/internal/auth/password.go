package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Password hashing parameters: the defaults of node argon2 (the NestJS API), so stored
// hashes stay interchangeable: argon2id, 64 MiB, 3 passes, 4 lanes, 32-byte hash,
// 16-byte random salt, version 19.
const (
	argonMemoryKiB   = 65536
	argonTime        = 3
	argonParallelism = 4
	argonKeyLength   = 32
	argonSaltLength  = 16
)

// Verification bounds: a stored hash with parameters outside them is rejected instead
// of letting one row allocate gigabytes or run for minutes.
const (
	maxMemoryKiB  = 1 << 20 // 1 GiB
	maxTime       = 64
	maxThreads    = 255
	minSaltLength = 8
	minKeyLength  = 4
	maxKeyLength  = 1024
)

var phcBase64 = base64.RawStdEncoding

// HashPassword returns an argon2id PHC string:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash> (unpadded standard base64).
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonParallelism, argonKeyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemoryKiB, argonTime,
		argonParallelism, phcBase64.EncodeToString(salt), phcBase64.EncodeToString(key)), nil
}

// VerifyPassword reports whether password matches an argon2id or argon2i PHC string
// (version 19), reading the cost parameters from the string. Any malformed or
// unsupported hash (including argon2d) is a mismatch, never a panic.
func VerifyPassword(encoded, password string) bool {
	h, ok := parsePHC(encoded)
	if !ok {
		return false
	}
	var key []byte
	if h.variant == "argon2id" {
		key = argon2.IDKey([]byte(password), h.salt, h.time, h.memory, h.threads, uint32(len(h.key)))
	} else {
		key = argon2.Key([]byte(password), h.salt, h.time, h.memory, h.threads, uint32(len(h.key)))
	}
	return subtle.ConstantTimeCompare(key, h.key) == 1
}

type phcHash struct {
	variant      string
	memory, time uint32
	threads      uint8
	salt, key    []byte
}

func parsePHC(encoded string) (phcHash, bool) {
	fields := strings.Split(encoded, "$")
	if len(fields) != 6 || fields[0] != "" {
		return phcHash{}, false
	}
	h := phcHash{variant: fields[1]}
	if h.variant != "argon2id" && h.variant != "argon2i" {
		return phcHash{}, false
	}
	if fields[2] != "v="+strconv.Itoa(argon2.Version) {
		return phcHash{}, false
	}
	params := map[string]uint64{}
	for _, param := range strings.Split(fields[3], ",") {
		name, raw, found := strings.Cut(param, "=")
		if !found || (name != "m" && name != "t" && name != "p") {
			return phcHash{}, false
		}
		if _, dup := params[name]; dup {
			return phcHash{}, false
		}
		value, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return phcHash{}, false
		}
		params[name] = value
	}
	if len(params) != 3 {
		return phcHash{}, false
	}
	memory, time, threads := params["m"], params["t"], params["p"]
	if time < 1 || time > maxTime || threads < 1 || threads > maxThreads ||
		memory < 8*threads || memory > maxMemoryKiB {
		return phcHash{}, false
	}
	h.memory, h.time, h.threads = uint32(memory), uint32(time), uint8(threads)

	var err error
	if h.salt, err = phcBase64.Strict().DecodeString(fields[4]); err != nil || len(h.salt) < minSaltLength {
		return phcHash{}, false
	}
	if h.key, err = phcBase64.Strict().DecodeString(fields[5]); err != nil ||
		len(h.key) < minKeyLength || len(h.key) > maxKeyLength {
		return phcHash{}, false
	}
	return h, true
}
