package config

import (
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x/db"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != "8000" || cfg.SecretKey != "default-secret-key" || cfg.AccessTokenTTL != 30*time.Minute ||
		cfg.DemoAccessTokenTTL != 15*time.Minute || cfg.DemoMaxMonitors != 3 || cfg.DemoMinFrequency != 60 ||
		cfg.MinFrequency != 60 || cfg.MaxMonitorsPerUser != 10 || cfg.StatusUptimeWindowHours != 24 ||
		cfg.StatusCacheTTL != 30*time.Second || cfg.ThrottleDefaultTTL != time.Minute || cfg.ThrottleDefaultLimit != 100 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if len(cfg.CORSOrigins) != 1 || cfg.CORSOrigins[0] != "*" {
		t.Fatalf("CORS default = %v, want [*]", cfg.CORSOrigins)
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	if _, err := Load(env(nil)); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("err = %v, want DATABASE_URL error", err)
	}
}

func TestProductionRejectsInsecureSecret(t *testing.T) {
	for _, secret := range []string{"", " ", "default-secret-key", "change-me-secret-key-sentinel", "change-me-to-a-random-secret"} {
		_, err := Load(env(map[string]string{
			"DATABASE_URL": "postgres://x/db", "APP_ENV": "production", "SECRET_KEY": secret,
			"CORS_ORIGINS": "https://app.example.com",
		}))
		if err == nil || !strings.Contains(err.Error(), "SECRET_KEY") {
			t.Fatalf("secret %q: err = %v, want SECRET_KEY error", secret, err)
		}
	}
}

func TestProductionCORSOrigins(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://x/db", "APP_ENV": "production", "SECRET_KEY": "s3cret-value"}
	for _, bad := range []string{"", "*", "https://a.com,", "https://a.com/path", "ftp://a.com", "https://user:pw@a.com", "not a url"} {
		values := map[string]string{"CORS_ORIGINS": bad}
		for k, v := range base {
			values[k] = v
		}
		if _, err := Load(env(values)); err == nil || !strings.Contains(err.Error(), "CORS_ORIGINS") {
			t.Fatalf("origins %q: err = %v, want CORS_ORIGINS error", bad, err)
		}
	}
	base["CORS_ORIGINS"] = "https://a.com, http://localhost:5173"
	cfg, err := Load(env(base))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if strings.Join(cfg.CORSOrigins, "|") != "https://a.com|http://localhost:5173" {
		t.Fatalf("origins = %v", cfg.CORSOrigins)
	}
}

func TestDevelopmentCORSOriginsList(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x/db", "CORS_ORIGINS": " http://a.com ,,http://b.com"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if strings.Join(cfg.CORSOrigins, "|") != "http://a.com|http://b.com" {
		t.Fatalf("origins = %v", cfg.CORSOrigins)
	}
}

func TestStatusSettingsMustBePositive(t *testing.T) {
	for _, key := range []string{"STATUS_UPTIME_WINDOW_HOURS", "STATUS_CACHE_TTL_SECONDS"} {
		for _, bad := range []string{"0", "-1", "abc"} {
			_, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x/db", key: bad}))
			if err == nil || !strings.Contains(err.Error(), key+" must be a positive finite number") {
				t.Fatalf("%s=%q: err = %v", key, bad, err)
			}
		}
	}
}
