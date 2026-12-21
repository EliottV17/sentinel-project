package seed

import (
	"context"
	"encoding/json"
	"fmt"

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

// DemoMonitor is one demo-monitors.json entry.
type DemoMonitor struct {
	SeedKey     *string         `json:"seed_key"`
	Name        string          `json:"name"`
	Target      any             `json:"target"`
	Frequency   int32           `json:"frequency"`
	CheckType   string          `json:"check_type"`
	CheckConfig json.RawMessage `json:"check_config"`
}

// Demo validates the manifest, then upserts the demo account (password re-hashed,
// is_demo forced) and its monitors by seed_key, private. Monitors the user added are
// kept. Like the NestJS DemoSeed it runs without a transaction.
func (s Seeder) Demo(ctx context.Context, manifest DemoManifest) error {
	if s.DemoMaxMonitors <= len(manifest.Monitors) {
		return fmt.Errorf("DEMO_MAX_MONITORS must leave at least one free monitor slot")
	}
	for _, monitor := range manifest.Monitors {
		if monitor.SeedKey == nil || *monitor.SeedKey == "" || !target.Valid(monitor.Target) {
			label := "undefined"
			if monitor.SeedKey != nil {
				label = *monitor.SeedKey
			}
			return fmt.Errorf("Invalid demo monitor manifest entry: %s", label) //nolint:staticcheck // NestJS message
		}
	}

	password := s.Getenv("DEMO_USER_PASSWORD")
	if password == "" {
		password = manifest.User.Password
	}
	email := s.Getenv("DEMO_USER_EMAIL")
	if email == "" {
		email = manifest.User.Email
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	q := store.New(s.DB)
	userID, err := q.UpsertDemoUser(ctx, store.UpsertDemoUserParams{Email: email, Password: hash})
	if err != nil {
		return fmt.Errorf("upsert demo user: %w", err)
	}
	for _, monitor := range manifest.Monitors {
		targetURL, _ := monitor.Target.(string)
		if err := q.UpsertSeedMonitor(ctx, store.UpsertSeedMonitorParams{
			Name:        monitor.Name,
			Target:      targetURL,
			Frequency:   monitor.Frequency,
			CheckType:   monitor.CheckType,
			CheckConfig: monitor.CheckConfig,
			IsPublic:    false,
			SeedKey:     monitor.SeedKey,
			UserID:      userID,
		}); err != nil {
			return fmt.Errorf("upsert demo monitor %s: %w", *monitor.SeedKey, err)
		}
	}
	return nil
}
