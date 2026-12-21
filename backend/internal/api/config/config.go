// Package config reads the API settings from the environment.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config holds every API setting. Load fills it from environment variables.
type Config struct {
	DatabaseURL string
	Port        string
	Production  bool

	SecretKey          string
	AccessTokenTTL     time.Duration
	DemoAccessTokenTTL time.Duration
	CORSOrigins        []string // "*" alone allows any origin

	DemoUserEmail      string
	DemoMaxMonitors    int
	DemoMinFrequency   int
	MinFrequency       int
	MaxMonitorsPerUser int

	StatusUptimeWindowHours float64
	StatusCacheTTL          time.Duration

	ThrottleDefaultTTL   time.Duration
	ThrottleDefaultLimit int
}

var insecureSecrets = map[string]bool{
	"default-secret-key":            true,
	"change-me-secret-key-sentinel": true,
	"change-me-to-a-random-secret":  true,
}

// Load builds the configuration from getenv (os.Getenv in production code).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseURL:   strings.TrimSpace(getenv("DATABASE_URL")),
		Port:          stringOr(getenv("PORT"), "8000"),
		Production:    getenv("APP_ENV") == "production",
		DemoUserEmail: getenv("DEMO_USER_EMAIL"),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	secret := getenv("SECRET_KEY")
	trimmed := strings.TrimSpace(secret)
	if cfg.Production && (trimmed == "" || insecureSecrets[trimmed]) {
		return Config{}, errors.New("in production, SECRET_KEY is mandatory and cannot be a default or placeholder value")
	}
	cfg.SecretKey = stringOr(secret, "default-secret-key")

	origins, err := corsOrigins(getenv("CORS_ORIGINS"), cfg.Production)
	if err != nil {
		return Config{}, err
	}
	cfg.CORSOrigins = origins

	var errs []error
	positiveInt := func(key string, fallback int) int {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return fallback
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 || value != math.Trunc(value) ||
			value > math.MaxInt32 {
			errs = append(errs, fmt.Errorf("%s must be a positive integer", key))
			return fallback
		}
		return int(value)
	}
	positive := func(key string, fallback float64) float64 {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return fallback
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 {
			errs = append(errs, fmt.Errorf("%s must be a positive finite number", key))
			return fallback
		}
		return value
	}

	cfg.AccessTokenTTL = time.Duration(positiveInt("ACCESS_TOKEN_EXPIRE_MINUTES", 30)) * time.Minute
	cfg.DemoAccessTokenTTL = time.Duration(positiveInt("DEMO_ACCESS_TOKEN_EXPIRE_MINUTES", 15)) * time.Minute
	cfg.DemoMaxMonitors = positiveInt("DEMO_MAX_MONITORS", 3)
	cfg.DemoMinFrequency = positiveInt("DEMO_MIN_FREQUENCY_SECONDS", 60)
	cfg.MinFrequency = positiveInt("MIN_MONITOR_FREQUENCY_SECONDS", 60)
	cfg.MaxMonitorsPerUser = positiveInt("MAX_MONITORS_PER_USER", 10)
	cfg.StatusUptimeWindowHours = positive("STATUS_UPTIME_WINDOW_HOURS", 24)
	cfg.StatusCacheTTL = time.Duration(positive("STATUS_CACHE_TTL_SECONDS", 30) * float64(time.Second))
	cfg.ThrottleDefaultTTL = time.Duration(positive("THROTTLE_DEFAULT_TTL", 60000) * float64(time.Millisecond))
	cfg.ThrottleDefaultLimit = positiveInt("THROTTLE_DEFAULT_LIMIT", 100)

	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func stringOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// corsOrigins outside production accepts any listed origins (or "*" when unset);
// production requires explicit http(s) origins without paths or credentials.
func corsOrigins(raw string, production bool) ([]string, error) {
	if !production {
		if raw == "" {
			return []string{"*"}, nil
		}
		var origins []string
		for _, origin := range strings.Split(raw, ",") {
			if origin = strings.TrimSpace(origin); origin != "" {
				origins = append(origins, origin)
			}
		}
		return origins, nil
	}

	invalid := errors.New("CORS_ORIGINS must contain explicit HTTP(S) origins in production")
	var origins []string
	for _, entry := range strings.Split(raw, ",") {
		origin := strings.TrimSpace(entry)
		if origin == "" || strings.Contains(origin, "*") {
			return nil, invalid
		}
		parsed, err := url.Parse(origin)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
			parsed.User != nil || parsed.Scheme+"://"+parsed.Host != origin {
			return nil, invalid
		}
		origins = append(origins, origin)
	}
	return origins, nil
}
