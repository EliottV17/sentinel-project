package seed

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/EliottV17/sentinel-project/backend/internal/target"
)

// DemoManifest is the demo account plus the monitors of seed/demo-monitors.json.
type DemoManifest struct {
	User     DemoUser
	Monitors []DemoMonitor
}

// DemoUser holds the fallback credentials; DEMO_USER_EMAIL and DEMO_USER_PASSWORD win.
type DemoUser struct {
	Email    string
	Password string
}

// DemoMonitor is one demo-monitors.json entry. Target, Frequency and CheckType keep
// the decoded JSON value so Demo can reject a wrong type with the manifest message.
type DemoMonitor struct {
	SeedKey     *string         `json:"seed_key"`
	Name        string          `json:"name"`
	Target      any             `json:"target"`
	Frequency   any             `json:"frequency"`
	CheckType   any             `json:"check_type"`
	CheckConfig json.RawMessage `json:"check_config"`
}

// demoCheckTypes are the check types the worker runs (the API's validCheckTypes).
var demoCheckTypes = map[string]bool{"http": true}

// demoMonitor is a validated DemoMonitor.
type demoMonitor struct {
	seedKey     string
	name        string
	target      string
	frequency   int32
	checkType   string
	checkConfig []byte
}

// validDemoMonitor checks one entry: a non-empty seed_key and a valid public target (the
// NestJS checks), plus what the TypeScript manifest type promised: a positive integer
// frequency that fits the 32-bit column, a check type the worker knows and an object
// check_config (missing means {}).
func validDemoMonitor(m DemoMonitor) (demoMonitor, bool) {
	if m.SeedKey == nil || *m.SeedKey == "" || !target.Valid(m.Target) {
		return demoMonitor{}, false
	}
	targetURL, _ := m.Target.(string)
	frequency, ok := demoFrequency(m.Frequency)
	if !ok {
		return demoMonitor{}, false
	}
	checkType, ok := m.CheckType.(string)
	if !ok || !demoCheckTypes[checkType] {
		return demoMonitor{}, false
	}
	checkConfig := []byte("{}")
	if len(m.CheckConfig) > 0 {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(m.CheckConfig, &object); err != nil || object == nil {
			return demoMonitor{}, false
		}
		checkConfig = m.CheckConfig
	}
	return demoMonitor{seedKey: *m.SeedKey, name: m.Name, target: targetURL, frequency: frequency,
		checkType: checkType, checkConfig: checkConfig}, true
}

// demoFrequency accepts a positive integer up to math.MaxInt32, as decoded JSON (float64
// or json.Number) or as a Go integer.
func demoFrequency(value any) (int32, bool) {
	var f float64
	switch v := value.(type) {
	case float64:
		f = v
	case json.Number:
		parsed, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	case int:
		f = float64(v)
	case int32:
		f = float64(v)
	case int64:
		f = float64(v)
	default:
		return 0, false
	}
	if f != math.Trunc(f) || f <= 0 || f > math.MaxInt32 {
		return 0, false
	}
	return int32(f), true
}

// Demo validates every manifest entry (see validDemoMonitor) before any write, then upserts the demo account (password re-hashed,
// is_demo forced) and its monitors by seed_key, private. Monitors the user added are
// kept. Like the NestJS DemoSeed it runs without a transaction.
func (s Seeder) Demo(ctx context.Context, manifest DemoManifest) error {
	if s.DemoMaxMonitors <= len(manifest.Monitors) {
		return fmt.Errorf("DEMO_MAX_MONITORS must leave at least one free monitor slot")
	}
	monitors := make([]demoMonitor, 0, len(manifest.Monitors))
	for _, entry := range manifest.Monitors {
		monitor, ok := validDemoMonitor(entry)
		if !ok {
			label := "undefined"
			if entry.SeedKey != nil {
				label = *entry.SeedKey
			}
			return fmt.Errorf("Invalid demo monitor manifest entry: %s", label) //nolint:staticcheck // NestJS message
		}
		monitors = append(monitors, monitor)
	}

	password := s.Getenv("DEMO_USER_PASSWORD")
	if password == "" {
		password = manifest.User.Password
	}
	email := s.Getenv("DEMO_USER_EMAIL")
	if email == "" {
		email = manifest.User.Email
	}
	hash, err := auth.HashPasswordContext(ctx, password)
	if err != nil {
		return err
	}
	q := store.New(s.DB)
	userID, err := q.UpsertDemoUser(ctx, store.UpsertDemoUserParams{Email: email, Password: hash})
	if err != nil {
		return fmt.Errorf("upsert demo user: %w", err)
	}
	for _, monitor := range monitors {
		seedKey := monitor.seedKey
		if err := q.UpsertSeedMonitor(ctx, store.UpsertSeedMonitorParams{
			Name:        monitor.name,
			Target:      monitor.target,
			Frequency:   monitor.frequency,
			CheckType:   monitor.checkType,
			CheckConfig: monitor.checkConfig,
			IsPublic:    false,
			SeedKey:     &seedKey,
			UserID:      userID,
		}); err != nil {
			return fmt.Errorf("upsert demo monitor %s: %w", seedKey, err)
		}
	}
	return nil
}
