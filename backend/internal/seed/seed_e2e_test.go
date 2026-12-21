//go:build e2e

// Port of sentinel-api/test/status-seed.e2e-spec.ts plus database-backed checks of the
// demo seed and the full `api seed` run. Needs DATABASE_URL naming a disposable database
// whose name contains "test" (load backend/e2e.env first). Tests share and
// truncate the database; they must not run in parallel.
package seed

import (
	"context"
	"errors"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/database"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const repoSeedDir = "../../../seed/"

var (
	migrateOnce sync.Once
	migrateErr  error
)

// testDatabase refuses anything but a test database, migrates it once, truncates every
// table and returns a pool closed at cleanup.
func testDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	raw := os.Getenv("DATABASE_URL")
	parsed, err := url.Parse(raw)
	if raw == "" || err != nil || !strings.Contains(strings.TrimPrefix(parsed.Path, "/"), "test") {
		t.Fatalf("Refusing to run e2e tests: DATABASE_URL must point at a disposable test database whose name contains \"test\" (e.g. sentinel_tests_db).")
	}
	migrateOnce.Do(func() { migrateErr = database.Migrate(context.Background(), raw) })
	if migrateErr != nil {
		t.Fatalf("migrate: %v", migrateErr)
	}
	pool, err := pgxpool.New(context.Background(), raw)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(context.Background(), `TRUNCATE alert, check_result, monitor, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return pool
}

type logRecorder struct {
	mu       sync.Mutex
	messages []string
}

func (l *logRecorder) log(message string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = append(l.messages, message)
}

func (l *logRecorder) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.messages...)
}

// envWith overlays values on the process environment.
func envWith(values map[string]string) func(string) string {
	return func(key string) string {
		if value, ok := values[key]; ok {
			return value
		}
		return os.Getenv(key)
	}
}

func statusSeeder(pool *pgxpool.Pool, owner string, log *logRecorder) Seeder {
	return Seeder{DB: pool, Getenv: envWith(map[string]string{"STATUS_OWNER_EMAIL": owner}), Log: log.log}
}

func entries(monitors ...map[string]any) []any {
	out := make([]any, len(monitors))
	for i, m := range monitors {
		out[i] = m
	}
	return out
}

func entry(seedKey, name, target string) map[string]any {
	return map[string]any{"seed_key": seedKey, "name": name, "target": target}
}

func mustUser(t *testing.T, pool *pgxpool.Pool, email string) store.User {
	t.Helper()
	user, err := store.New(pool).GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("user %s: %v", email, err)
	}
	return user
}

func userMissing(t *testing.T, pool *pgxpool.Pool, email string) bool {
	t.Helper()
	_, err := store.New(pool).GetUserByEmail(context.Background(), email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	return errors.Is(err, pgx.ErrNoRows)
}

func monitorsOf(t *testing.T, pool *pgxpool.Pool, userID int32) []store.Monitor {
	t.Helper()
	monitors, err := store.New(pool).ListMonitorsByUser(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return monitors
}

func bySeedKey(monitors []store.Monitor) map[string]store.Monitor {
	out := map[string]store.Monitor{}
	for _, m := range monitors {
		if m.SeedKey != nil {
			out[*m.SeedKey] = m
		}
	}
	return out
}

func insertUser(t *testing.T, pool *pgxpool.Pool, email, username, password string, active, demo bool) int32 {
	t.Helper()
	var id int32
	err := pool.QueryRow(context.Background(), `
		INSERT INTO users (name, last_name, username, email, password, created_at, updated_at, status, is_active, is_demo)
		VALUES ('Fixture', 'User', $1, $2, $3, now() AT TIME ZONE 'utc', now() AT TIME ZONE 'utc', 'Active', $4, $5)
		RETURNING id`, username, email, password, active, demo).Scan(&id)
	if err != nil {
		t.Fatalf("insert user %s: %v", email, err)
	}
	return id
}

func insertMonitor(t *testing.T, pool *pgxpool.Pool, userID int32, name string, seedKey *string, public bool) int32 {
	t.Helper()
	var id int32
	err := pool.QueryRow(context.Background(), `
		INSERT INTO monitor (name, target, frequency, state, created_at, check_type, check_config, consecutive_failures, user_id, seed_key, is_public)
		VALUES ($1, 'https://example.com/private', 60, 'Active', now() AT TIME ZONE 'utc', 'http', '{}', 0, $2, $3, $4)
		RETURNING id`, name, userID, seedKey, public).Scan(&id)
	if err != nil {
		t.Fatalf("insert monitor %s: %v", name, err)
	}
	return id
}

func insertCheck(t *testing.T, pool *pgxpool.Pool, monitorID int32, latency float64) int32 {
	t.Helper()
	var id int32
	err := pool.QueryRow(context.Background(),
		`INSERT INTO check_result (monitor_id, state, created_at, latency_ms) VALUES ($1, 'Healthy', $2, $3) RETURNING id`,
		monitorID, time.Now().UTC(), latency).Scan(&id)
	if err != nil {
		t.Fatalf("insert check: %v", err)
	}
	return id
}

func checkIDs(t *testing.T, pool *pgxpool.Pool, monitorIDs ...int32) []int32 {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT id FROM check_result WHERE monitor_id = ANY($1) ORDER BY id`, monitorIDs)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestE2ESeedStatusUpdatesInPlaceAndPreservesOmittedMonitors(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	owner := "status-test-synthetic@example.test"
	log := &logRecorder{}
	s := statusSeeder(pool, owner, log)
	manifest := entries(
		entry("synthetic-status-one", "Synthetic Status One", "https://example.com/one"),
		entry("synthetic-status-two", "Synthetic Status Two", "https://example.com/two"),
	)
	if err := s.Status(ctx, manifest); err != nil {
		t.Fatalf("seed: %v", err)
	}
	user := mustUser(t, pool, owner)
	if user.IsDemo || user.IsActive || user.Password != DisabledOwnerPassword || user.Username != owner ||
		user.Name != "Public Status" || user.LastName != "Owner" {
		t.Fatalf("owner = %+v", user)
	}
	seeded := bySeedKey(monitorsOf(t, pool, user.ID))
	if len(seeded) != 2 {
		t.Fatalf("seeded = %d monitors, want 2", len(seeded))
	}
	for key, m := range seeded {
		if !m.IsPublic || m.State != "Active" || m.Frequency != 60 || m.CheckType != "http" || string(m.CheckConfig) != "{}" {
			t.Fatalf("monitor %s = %+v", key, m)
		}
	}
	first, omitted := seeded["synthetic-status-one"], seeded["synthetic-status-two"]
	firstHistory := insertCheck(t, pool, first.ID, 1)
	omittedHistory := insertCheck(t, pool, omitted.ID, 3)

	renamed := entry("synthetic-status-one", "Updated public monitor", "https://example.com/one")
	if err := s.Status(ctx, entries(renamed)); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	after := bySeedKey(monitorsOf(t, pool, user.ID))
	if len(after) != 2 {
		t.Fatalf("monitors after reseed = %d, want 2 (omitted kept)", len(after))
	}
	if got := after["synthetic-status-one"]; got.ID != first.ID || got.Name != "Updated public monitor" || !got.IsPublic {
		t.Fatalf("updated = %+v", got)
	}
	if got := after["synthetic-status-two"]; got.ID != omitted.ID || got.IsPublic {
		t.Fatalf("omitted = %+v, want kept and hidden", got)
	}
	if ids := checkIDs(t, pool, first.ID, omitted.ID); !reflect.DeepEqual(ids, []int32{firstHistory, omittedHistory}) {
		t.Fatalf("history = %v, want both rows kept", ids)
	}
	want := []string{"Status publication reconciliation hid 0 monitor(s)", "Status publication reconciliation hid 1 monitor(s)"}
	if got := log.all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestE2ESeedStatusPreservesPrivateMonitorsThroughRepeatSeeding(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	owner := "status-test-private@example.test"
	normal := insertUser(t, pool, "status-private-normal@example.test", "status-private-normal@example.test", "not-used", true, false)
	demo := insertUser(t, pool, "status-private-demo@example.test", "status-private-demo@example.test", "not-used", true, true)
	private := []int32{
		insertMonitor(t, pool, normal, "Private monitor 0", nil, false),
		insertMonitor(t, pool, demo, "Private monitor 1", nil, false),
	}
	history := []int32{insertCheck(t, pool, private[0], 1), insertCheck(t, pool, private[1], 2)}
	manifest := entries(entry("private-monitor-retention", "Public fixture status", "https://example.com/public"))

	log := &logRecorder{}
	s := statusSeeder(pool, owner, log)
	if err := s.Status(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	snapshot := append(monitorsOf(t, pool, normal), monitorsOf(t, pool, demo)...)
	if err := s.Status(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	again := append(monitorsOf(t, pool, normal), monitorsOf(t, pool, demo)...)
	if !reflect.DeepEqual(again, snapshot) {
		t.Fatalf("private monitors changed:\n%+v\n%+v", snapshot, again)
	}
	for _, m := range again {
		if m.IsPublic {
			t.Fatalf("private monitor %d became public", m.ID)
		}
	}
	if ids := checkIDs(t, pool, private...); !reflect.DeepEqual(ids, history) {
		t.Fatalf("history = %v, want %v", ids, history)
	}
	if got := log.all(); got[len(got)-1] != "Status publication reconciliation hid 0 monitor(s)" {
		t.Fatalf("log = %q", got)
	}
}

func TestE2ESeedStatusOwnerSwitchHidesPreviousOwnerWithoutDeleting(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	previous, current := "status-previous@example.test", "status-current@example.test"
	manifest := entries(entry("switch-retained", "Retained status", "https://example.com/status"))
	log := &logRecorder{}
	if err := statusSeeder(pool, previous, log).Status(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	previousOwner := mustUser(t, pool, previous)
	before := monitorsOf(t, pool, previousOwner.ID)
	if len(before) != 1 || !before[0].IsPublic {
		t.Fatalf("previous owner monitors = %+v", before)
	}
	history := insertCheck(t, pool, before[0].ID, 2)

	if err := statusSeeder(pool, current, log).Status(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	after := monitorsOf(t, pool, previousOwner.ID)
	if len(after) != 1 || after[0].IsPublic {
		t.Fatalf("previous owner monitors after switch = %+v, want one hidden", after)
	}
	hidden := after[0]
	hidden.IsPublic = before[0].IsPublic
	if !reflect.DeepEqual(hidden, before[0]) {
		t.Fatalf("hidden monitor changed beyond is_public:\n%+v\n%+v", before[0], after[0])
	}
	if userMissing(t, pool, previous) || userMissing(t, pool, current) {
		t.Fatal("an owner account was deleted or not created")
	}
	if ids := checkIDs(t, pool, before[0].ID); !reflect.DeepEqual(ids, []int32{history}) {
		t.Fatalf("history = %v", ids)
	}
	if got := log.all(); got[1] != "Status publication reconciliation hid 1 monitor(s)" {
		t.Fatalf("log = %q", got)
	}
}

func TestE2ESeedStatusRejectsOrdinaryAccountCollision(t *testing.T) {
	pool := testDatabase(t)
	collision := "status-collision@example.test"
	id := insertUser(t, pool, collision, collision, "$argon2id$unchanged-ordinary-password", true, false)
	before := mustUser(t, pool, collision)

	err := statusSeeder(pool, collision, &logRecorder{}).Status(context.Background(),
		entries(entry("collision-monitor", "Collision", "https://example.com")))
	if err == nil || err.Error() != "STATUS_OWNER_EMAIL "+collision+" already belongs to an account; refusing to take it over" {
		t.Fatalf("error = %v", err)
	}
	if after := mustUser(t, pool, collision); !reflect.DeepEqual(after, before) {
		t.Fatalf("account changed: %+v -> %+v", before, after)
	}
	if n := len(monitorsOf(t, pool, id)); n != 0 {
		t.Fatalf("monitors = %d, want 0", n)
	}
}

func TestE2ESeedStatusReportsUniqueViolationAsCollision(t *testing.T) {
	pool := testDatabase(t)
	owner := "status-username-collision@example.test"
	// Another account already uses the owner email as its username: creating the owner
	// violates ix_users_username inside the transaction.
	other := insertUser(t, pool, "someone-else@example.test", owner, "not-used", true, false)

	err := statusSeeder(pool, owner, &logRecorder{}).Status(context.Background(),
		entries(entry("collision-monitor", "Collision", "https://example.com")))
	if err == nil || err.Error() != "STATUS_OWNER_EMAIL "+owner+" collided with an existing account; refusing to take it over" {
		t.Fatalf("error = %v", err)
	}
	if !userMissing(t, pool, owner) {
		t.Fatal("owner was created despite the collision")
	}
	var monitors int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM monitor`).Scan(&monitors); err != nil {
		t.Fatal(err)
	}
	if monitors != 0 || len(monitorsOf(t, pool, other)) != 0 {
		t.Fatalf("monitors = %d, want 0 (transaction rolled back)", monitors)
	}
}

func TestE2ESeedStatusRejectsUnsafeTargetsBeforeCreatingOwner(t *testing.T) {
	pool := testDatabase(t)
	for _, target := range []string{
		"http://127.0.0.1/admin",
		"http://10.10.0.2/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data",
	} {
		owner := "status-unsafe@example.test"
		err := statusSeeder(pool, owner, &logRecorder{}).Status(context.Background(), entries(entry("unsafe", "Unsafe", target)))
		if err == nil || err.Error() != "Invalid status monitor manifest entry: unsafe" {
			t.Fatalf("%s: error = %v", target, err)
		}
		if !userMissing(t, pool, owner) {
			t.Fatalf("%s: owner created", target)
		}
	}
}

func TestE2ESeedStatusWithoutOwnerHidesEveryPublicMonitor(t *testing.T) {
	pool := testDatabase(t)
	user := insertUser(t, pool, "public-owner@example.test", "public-owner@example.test", "x", true, false)
	insertMonitor(t, pool, user, "Public A", nil, true)
	insertMonitor(t, pool, user, "Public B", ptr("kept-key"), true)
	insertMonitor(t, pool, user, "Private", nil, false)
	log := &logRecorder{}
	if err := statusSeeder(pool, "", log).Status(context.Background(), []any{}); err != nil {
		t.Fatal(err)
	}
	for _, m := range monitorsOf(t, pool, user) {
		if m.IsPublic {
			t.Fatalf("monitor %s still public", m.Name)
		}
	}
	if got := log.all(); !reflect.DeepEqual(got, []string{"Status publication reconciliation hid 2 monitor(s)"}) {
		t.Fatalf("log = %q", got)
	}
}

func TestE2ESeedDemoRestoresManifestAndKeepsExtraMonitors(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	email, password := "demo-seed-test@example.test", "DemoPassword123!"
	s := Seeder{DB: pool, Getenv: envWith(map[string]string{"DEMO_USER_EMAIL": "", "DEMO_USER_PASSWORD": ""}), DemoMaxMonitors: 3}
	manifest := DemoManifest{User: DemoUser{Email: email, Password: password}, Monitors: []DemoMonitor{
		{SeedKey: ptr("example-website"), Name: "Example Website", Target: "https://example.com", Frequency: 60, CheckType: "http", CheckConfig: []byte(`{}`)},
		{SeedKey: ptr("github-api"), Name: "GitHub API", Target: "https://api.github.com", Frequency: 60, CheckType: "http", CheckConfig: []byte(`{}`)},
	}}
	if err := s.Demo(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	user := mustUser(t, pool, email)
	if !user.IsDemo || !user.IsActive || user.Username != email || user.Name != "Demo" || !auth.VerifyPassword(user.Password, password) {
		t.Fatalf("demo user = %+v", user)
	}
	seeded := bySeedKey(monitorsOf(t, pool, user.ID))
	edited := seeded["example-website"]
	if _, err := pool.Exec(ctx, `UPDATE monitor SET name = 'User-edited name', target = 'https://user-edited.example',
		frequency = 120, check_config = '{"edited":true}', consecutive_failures = 4, is_public = TRUE WHERE id = $1`, edited.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET is_demo = FALSE, password = 'changed' WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	extra := insertMonitor(t, pool, user.ID, "My personal monitor", nil, false)
	extraBefore := monitorsOf(t, pool, user.ID)

	if err := s.Demo(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	if err := s.Demo(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	user = mustUser(t, pool, email)
	if !user.IsDemo || !auth.VerifyPassword(user.Password, password) {
		t.Fatalf("demo user not restored: %+v", user)
	}
	all := monitorsOf(t, pool, user.ID)
	if len(all) != 3 {
		t.Fatalf("monitors = %d, want 2 seeded + 1 extra", len(all))
	}
	restored := bySeedKey(all)["example-website"]
	if restored.ID != edited.ID || restored.Name != "Example Website" || restored.Target != "https://example.com" ||
		restored.Frequency != 60 || string(restored.CheckConfig) != "{}" || restored.ConsecutiveFailures != 0 || restored.IsPublic {
		t.Fatalf("restored = %+v", restored)
	}
	for _, m := range all {
		if m.ID == extra {
			for _, b := range extraBefore {
				if b.ID == extra && !reflect.DeepEqual(b, m) {
					t.Fatalf("extra monitor changed: %+v -> %+v", b, m)
				}
			}
		}
	}
}

func TestE2ESeedDemoRejectsInvalidEntryWithoutWritingAndDefaultsCheckConfig(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	email, password := "demo-seed-invalid@example.test", "DemoPassword123!"
	s := Seeder{DB: pool, Getenv: envWith(map[string]string{"DEMO_USER_EMAIL": "", "DEMO_USER_PASSWORD": ""}), DemoMaxMonitors: 3}
	valid := DemoMonitor{SeedKey: ptr("example-website"), Name: "Example Website", Target: "https://example.com",
		Frequency: 60, CheckType: "http"}
	invalid := DemoMonitor{SeedKey: ptr("bad-frequency"), Name: "Bad", Target: "https://api.github.com",
		Frequency: 0, CheckType: "http", CheckConfig: []byte(`{}`)}

	err := s.Demo(ctx, DemoManifest{User: DemoUser{Email: email, Password: password}, Monitors: []DemoMonitor{valid, invalid}})
	if err == nil || err.Error() != "Invalid demo monitor manifest entry: bad-frequency" {
		t.Fatalf("Demo(invalid entry) = %v", err)
	}
	if !userMissing(t, pool, email) {
		t.Fatal("an invalid manifest created the demo user")
	}
	var monitors int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM monitor`).Scan(&monitors); err != nil {
		t.Fatal(err)
	}
	if monitors != 0 {
		t.Fatalf("an invalid manifest wrote %d monitor(s)", monitors)
	}

	if err := s.Demo(ctx, DemoManifest{User: DemoUser{Email: email, Password: password}, Monitors: []DemoMonitor{valid}}); err != nil {
		t.Fatal(err)
	}
	seeded := bySeedKey(monitorsOf(t, pool, mustUser(t, pool, email).ID))["example-website"]
	if string(seeded.CheckConfig) != "{}" || seeded.CheckType != "http" || seeded.Frequency != 60 {
		t.Fatalf("seeded monitor = %+v, want check_config {} and check_type http every 60 s", seeded)
	}
}

func TestE2ESeedRunIsIdempotent(t *testing.T) {
	pool := testDatabase(t)
	ctx := context.Background()
	getenv := envWith(map[string]string{
		"DEMO_MONITORS_MANIFEST_PATH":   repoSeedDir + "demo-monitors.json",
		"STATUS_MONITORS_MANIFEST_PATH": repoSeedDir + "status-monitors.json",
	})
	demoEmail, demoPassword, owner := getenv("DEMO_USER_EMAIL"), getenv("DEMO_USER_PASSWORD"), getenv("STATUS_OWNER_EMAIL")
	if demoEmail == "" || demoPassword == "" || owner == "" {
		t.Fatal("load backend/e2e.env: DEMO_USER_EMAIL, DEMO_USER_PASSWORD and STATUS_OWNER_EMAIL are required")
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	var snapshots [][]store.Monitor
	for i := 0; i < 2; i++ {
		if err := Run(ctx, cfg, pool, getenv); err != nil {
			t.Fatalf("run #%d: %v", i+1, err)
		}
		demo := mustUser(t, pool, demoEmail)
		ownerUser := mustUser(t, pool, owner)
		if !demo.IsDemo || !auth.VerifyPassword(demo.Password, demoPassword) || ownerUser.IsActive || ownerUser.IsDemo {
			t.Fatalf("run #%d: demo %+v owner %+v", i+1, demo, ownerUser)
		}
		demoMonitors := bySeedKey(monitorsOf(t, pool, demo.ID))
		if len(demoMonitors) != 2 || demoMonitors["example-website"].IsPublic || demoMonitors["github-api"].Target != "https://api.github.com" {
			t.Fatalf("run #%d: demo monitors %+v", i+1, demoMonitors)
		}
		statusMonitors := bySeedKey(monitorsOf(t, pool, ownerUser.ID))
		if m := statusMonitors["example-org"]; len(statusMonitors) != 1 || !m.IsPublic || m.Name != "Example Organization" || m.Frequency != 60 {
			t.Fatalf("run #%d: status monitors %+v", i+1, statusMonitors)
		}
		snapshots = append(snapshots, append(monitorsOf(t, pool, demo.ID), monitorsOf(t, pool, ownerUser.ID)...))
	}
	if !reflect.DeepEqual(snapshots[0], snapshots[1]) {
		t.Fatalf("second run changed monitors:\n%+v\n%+v", snapshots[0], snapshots[1])
	}
	var users int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 2 {
		t.Fatalf("users = %d (%v), want 2", users, err)
	}
}

func TestE2ESeedRunWithoutOwnerSkipsStatusManifest(t *testing.T) {
	pool := testDatabase(t)
	user := insertUser(t, pool, "public-owner@example.test", "public-owner@example.test", "x", true, false)
	insertMonitor(t, pool, user, "Public", nil, true)
	getenv := envWith(map[string]string{
		"STATUS_OWNER_EMAIL":            "",
		"DEMO_MONITORS_MANIFEST_PATH":   repoSeedDir + "demo-monitors.json",
		"STATUS_MONITORS_MANIFEST_PATH": "/nonexistent/status-monitors.json",
	})
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), cfg, pool, getenv); err != nil {
		t.Fatal(err)
	}
	if monitorsOf(t, pool, user)[0].IsPublic {
		t.Fatal("public monitor not hidden without STATUS_OWNER_EMAIL")
	}
}

func ptr[T any](v T) *T { return &v }
