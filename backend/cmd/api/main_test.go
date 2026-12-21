package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCommandName(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "serve"},
		{[]string{}, "serve"},
		{[]string{"serve"}, "serve"},
		{[]string{"migrate"}, "migrate"},
		{[]string{"seed"}, "seed"},
	} {
		got, err := commandName(tc.args)
		if err != nil || got != tc.want {
			t.Fatalf("commandName(%q) = %q, %v; want %q", tc.args, got, err, tc.want)
		}
	}
	if _, err := commandName([]string{"bogus"}); err == nil || !strings.Contains(err.Error(), `unknown command "bogus"`) {
		t.Fatalf("bogus: err = %v", err)
	}
}

func TestMigrateNeedsOnlyDatabaseURL(t *testing.T) {
	err := run(context.Background(), []string{"migrate"}, func(string) string { return "" })
	if err == nil || err.Error() != "DATABASE_URL is required" {
		t.Fatalf("err = %v, want DATABASE_URL is required", err)
	}

	// Production settings without SECRET_KEY/CORS_ORIGINS must not block migrations: the
	// command gets as far as connecting (port 1 refuses the connection).
	env := map[string]string{
		"APP_ENV":      "production",
		"DATABASE_URL": "postgres://postgres:postgres@127.0.0.1:1/sentinel_tests_db?connect_timeout=2",
	}
	err = run(context.Background(), []string{"migrate"}, func(key string) string { return env[key] })
	if err == nil {
		t.Fatal("migrate against a closed port succeeded")
	}
	if strings.Contains(err.Error(), "SECRET_KEY") || strings.Contains(err.Error(), "CORS_ORIGINS") {
		t.Fatalf("migrate ran the full API config: %v", err)
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	handler := http.NotFoundHandler()
	server := newHTTPServer(":8000", handler)
	if server.Addr != ":8000" || server.Handler == nil {
		t.Fatalf("server = %+v", server)
	}
	for name, tc := range map[string]struct{ got, want time.Duration }{
		"ReadHeaderTimeout": {server.ReadHeaderTimeout, 10 * time.Second},
		"ReadTimeout":       {server.ReadTimeout, 15 * time.Second},
		"WriteTimeout":      {server.WriteTimeout, 30 * time.Second},
		"IdleTimeout":       {server.IdleTimeout, 60 * time.Second},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", name, tc.got, tc.want)
		}
	}
}

func TestServeAndSeedRequireAPIConfig(t *testing.T) {
	for _, args := range [][]string{nil, {"serve"}, {"seed"}} {
		err := run(context.Background(), args, func(string) string { return "" })
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
			t.Fatalf("%q: err = %v", args, err)
		}
	}
}
