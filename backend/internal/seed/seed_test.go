package seed

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// noDB fails the test on any database access: every case below must be rejected first.
type noDB struct{ t *testing.T }

var errNoDB = errors.New("unexpected database access")

func (d noDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	d.t.Error(errNoDB)
	return pgconn.CommandTag{}, errNoDB
}

func (d noDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	d.t.Error(errNoDB)
	return nil, errNoDB
}

func (d noDB) QueryRow(context.Context, string, ...any) pgx.Row {
	d.t.Error(errNoDB)
	return errRow{}
}

func (d noDB) Begin(context.Context) (pgx.Tx, error) {
	d.t.Error(errNoDB)
	return nil, errNoDB
}

type errRow struct{}

func (errRow) Scan(...any) error { return errNoDB }

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func manifest(t *testing.T, raw string) any {
	t.Helper()
	value, err := ParseJSON([]byte(raw))
	if err != nil {
		t.Fatalf("ParseJSON(%s): %v", raw, err)
	}
	return value
}

func assertErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestRunRequiresDemoCredentials(t *testing.T) {
	for _, values := range []map[string]string{
		{},
		{"DEMO_USER_EMAIL": "demo@sentinel.dev"},
		{"DEMO_USER_PASSWORD": "DemoPassword123!"},
	} {
		err := run(context.Background(), config.Config{DemoMaxMonitors: 3}, noDB{t}, env(values))
		assertErr(t, err, "DEMO_USER_EMAIL and DEMO_USER_PASSWORD must be configured")
	}
}

func TestRunReportsUnreadableManifest(t *testing.T) {
	err := run(context.Background(), config.Config{DemoMaxMonitors: 3}, noDB{t}, env(map[string]string{
		"DEMO_USER_EMAIL": "demo@sentinel.dev", "DEMO_USER_PASSWORD": "DemoPassword123!",
		"DEMO_MONITORS_MANIFEST_PATH": t.TempDir() + "/missing.json",
	}))
	if err == nil {
		t.Fatal("run with a missing manifest succeeded")
	}
}

func TestStatusSeedRejectsNonArrayManifest(t *testing.T) {
	s := Seeder{DB: noDB{t}, Getenv: env(nil)}
	for _, raw := range []string{`{}`, `null`, `"x"`, `3`} {
		assertErr(t, s.Status(context.Background(), manifest(t, raw)), "Status monitor manifest must be an array")
	}
}

func TestStatusSeedValidatesEveryEntryBeforeDatabaseAccess(t *testing.T) {
	valid := `{"seed_key":"ok","name":"Ok","target":"https://example.com"}`
	cases := []struct {
		name, entry, want string
	}{
		{"null entry", `null`, "unknown"},
		{"number entry", `5`, "unknown"},
		{"array entry", `[]`, "unknown"},
		{"missing seed_key", `{"name":"A","target":"https://example.com"}`, "unknown"},
		{"null seed_key", `{"seed_key":null,"name":"A","target":"https://example.com"}`, "unknown"},
		{"numeric seed_key", `{"seed_key":5,"name":"A","target":"https://example.com"}`, "5"},
		{"blank seed_key", `{"seed_key":" \t\u00a0","name":"A","target":"https://example.com"}`, " \t\u00a0"},
		{"duplicate seed_key", `{"seed_key":"ok","name":"Again","target":"https://example.com"}`, "ok"},
		{"blank name", `{"seed_key":"k","name":"  ","target":"https://example.com"}`, "k"},
		{"non-string name", `{"seed_key":"k","name":1,"target":"https://example.com"}`, "k"},
		{"non-string target", `{"seed_key":"k","name":"A","target":1}`, "k"},
		{"loopback target", `{"seed_key":"k","name":"A","target":"http://127.0.0.1/admin"}`, "k"},
		{"private target", `{"seed_key":"k","name":"A","target":"http://10.10.0.2/"}`, "k"},
		{"lan target", `{"seed_key":"k","name":"A","target":"http://192.168.1.1/"}`, "k"},
		{"metadata target", `{"seed_key":"k","name":"A","target":"http://169.254.169.254/latest/meta-data"}`, "k"},
		{"ftp target", `{"seed_key":"k","name":"A","target":"ftp://example.com"}`, "k"},
		{"zero frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":0}`, "k"},
		{"negative frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":-1}`, "k"},
		{"fractional frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":1.5}`, "k"},
		{"null frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":null}`, "k"},
		{"string frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":"60"}`, "k"},
		{"int32 overflow frequency", `{"seed_key":"k","name":"A","target":"https://example.com","frequency":2147483648}`, "k"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A malformed owner email proves the manifest is validated before the owner checks.
			s := Seeder{DB: noDB{t}, Getenv: env(map[string]string{"STATUS_OWNER_EMAIL": "not-an-email"})}
			err := s.Status(context.Background(), manifest(t, "["+valid+","+tc.entry+"]"))
			assertErr(t, err, "Invalid status monitor manifest entry: "+tc.want)
		})
	}
}

func TestStatusSeedValidatesOwnerBeforeDatabaseAccess(t *testing.T) {
	entries := `[{"seed_key":"example-website","name":"Example Website","target":"https://example.com/api","frequency":60}]`
	cases := []struct {
		name  string
		env   map[string]string
		error string
	}{
		{"malformed owner", map[string]string{"STATUS_OWNER_EMAIL": "not-an-email"},
			"STATUS_OWNER_EMAIL must be a valid email address"},
		{"owner with space", map[string]string{"STATUS_OWNER_EMAIL": "owner name@example.test"},
			"STATUS_OWNER_EMAIL must be a valid email address"},
		{"owner without dot", map[string]string{"STATUS_OWNER_EMAIL": "owner@example"},
			"STATUS_OWNER_EMAIL must be a valid email address"},
		{"owner is demo", map[string]string{"STATUS_OWNER_EMAIL": "Demo@Example.test", "DEMO_USER_EMAIL": "demo@example.TEST"},
			"STATUS_OWNER_EMAIL must be different from DEMO_USER_EMAIL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Seeder{DB: noDB{t}, Getenv: env(tc.env)}
			assertErr(t, s.Status(context.Background(), manifest(t, entries)), tc.error)
		})
	}
}

func TestDemoSeedValidatesBeforeDatabaseAccess(t *testing.T) {
	monitors := func(t *testing.T, raw string) []DemoMonitor {
		t.Helper()
		var list []DemoMonitor
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			t.Fatal(err)
		}
		return list
	}
	two := `[{"seed_key":"a","name":"A","target":"https://example.com","frequency":60,"check_type":"http","check_config":{}},
		{"seed_key":"b","name":"B","target":"https://api.github.com","frequency":60,"check_type":"http","check_config":{}}]`
	user := DemoUser{Email: "demo@sentinel.dev", Password: "DemoPassword123!"}

	s := Seeder{DB: noDB{t}, Getenv: env(nil), DemoMaxMonitors: 2}
	assertErr(t, s.Demo(context.Background(), DemoManifest{User: user, Monitors: monitors(t, two)}),
		"DEMO_MAX_MONITORS must leave at least one free monitor slot")

	s.DemoMaxMonitors = 3
	bad := `[{"seed_key":"bad","name":"Bad","target":"http://localhost:8000","frequency":60,"check_type":"http","check_config":{}}]`
	assertErr(t, s.Demo(context.Background(), DemoManifest{User: user, Monitors: monitors(t, bad)}),
		"Invalid demo monitor manifest entry: bad")
	missingKey := `[{"name":"NoKey","target":"https://example.com","frequency":60,"check_type":"http","check_config":{}}]`
	assertErr(t, s.Demo(context.Background(), DemoManifest{User: user, Monitors: monitors(t, missingKey)}),
		"Invalid demo monitor manifest entry: undefined")
	emptyKey := `[{"seed_key":"","name":"Empty","target":"https://example.com","frequency":60,"check_type":"http","check_config":{}}]`
	assertErr(t, s.Demo(context.Background(), DemoManifest{User: user, Monitors: monitors(t, emptyKey)}),
		"Invalid demo monitor manifest entry: ")
}

func TestDemoSeedValidatesEveryEntryFieldBeforeDatabaseAccess(t *testing.T) {
	valid := `{"seed_key":"ok","name":"Ok","target":"https://example.com","frequency":60,"check_type":"http","check_config":{}}`
	entry := func(fields string) string {
		return `{"seed_key":"k","name":"K","target":"https://example.com"` + fields + `}`
	}
	cases := []struct{ name, entry string }{
		{"missing frequency", entry(`,"check_type":"http","check_config":{}`)},
		{"null frequency", entry(`,"frequency":null,"check_type":"http","check_config":{}`)},
		{"zero frequency", entry(`,"frequency":0,"check_type":"http","check_config":{}`)},
		{"negative frequency", entry(`,"frequency":-60,"check_type":"http","check_config":{}`)},
		{"fractional frequency", entry(`,"frequency":60.5,"check_type":"http","check_config":{}`)},
		{"string frequency", entry(`,"frequency":"60","check_type":"http","check_config":{}`)},
		{"int32 overflow frequency", entry(`,"frequency":2147483648,"check_type":"http","check_config":{}`)},
		{"missing check_type", entry(`,"frequency":60,"check_config":{}`)},
		{"null check_type", entry(`,"frequency":60,"check_type":null,"check_config":{}`)},
		{"empty check_type", entry(`,"frequency":60,"check_type":"","check_config":{}`)},
		{"unknown check_type", entry(`,"frequency":60,"check_type":"tcp","check_config":{}`)},
		{"non-string check_type", entry(`,"frequency":60,"check_type":1,"check_config":{}`)},
		{"array check_config", entry(`,"frequency":60,"check_type":"http","check_config":[]`)},
		{"string check_config", entry(`,"frequency":60,"check_type":"http","check_config":"{}"`)},
		{"number check_config", entry(`,"frequency":60,"check_type":"http","check_config":1`)},
		{"null check_config", entry(`,"frequency":60,"check_type":"http","check_config":null`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var list []DemoMonitor
			if err := json.Unmarshal([]byte("["+valid+","+tc.entry+"]"), &list); err != nil {
				t.Fatalf("decode manifest: %v", err)
			}
			s := Seeder{DB: noDB{t}, Getenv: env(nil), DemoMaxMonitors: 3}
			err := s.Demo(context.Background(), DemoManifest{
				User: DemoUser{Email: "demo@sentinel.dev", Password: "DemoPassword123!"}, Monitors: list,
			})
			assertErr(t, err, "Invalid demo monitor manifest entry: k")
		})
	}
}
