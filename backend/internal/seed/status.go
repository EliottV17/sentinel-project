package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/EliottV17/sentinel-project/backend/internal/target"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DisabledOwnerPassword is stored as the status owner's password. It is deliberately not
// an argon2 hash, so normal authentication rejects it.
const DisabledOwnerPassword = "STATUS_SEED_DISABLED_PASSWORD_SENTINEL"

// jsWhitespace is JavaScript's \s (WhiteSpace and LineTerminator), as used by trim().
const jsWhitespace = "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a" +
	"\u2028\u2029\u202f\u205f\u3000\ufeff"

// ownerEmailPattern is /^[^\s@]+@[^\s@]+\.[^\s@]+$/ with JavaScript's \s.
var ownerEmailPattern = func() *regexp.Regexp {
	class := `[^` + regexp.QuoteMeta(jsWhitespace) + `@]+`
	return regexp.MustCompile(`^` + class + `@` + class + `\.` + class + `$`)
}()

func jsTrim(s string) string {
	return strings.Trim(s, jsWhitespace)
}

type statusMonitor struct {
	seedKey   string
	name      string
	target    string
	frequency int32
}

// Status publishes the manifest monitors (decoded JSON, see ParseJSON) under the disabled
// STATUS_OWNER_EMAIL account and hides every other public monitor, in one transaction.
// Without STATUS_OWNER_EMAIL it only hides every public monitor. Omitted monitors and
// check history are never deleted.
func (s Seeder) Status(ctx context.Context, manifest any) error {
	entries, ok := manifest.([]any)
	if !ok {
		return errors.New("Status monitor manifest must be an array") //nolint:staticcheck // NestJS message
	}
	monitors, err := validateStatusManifest(entries)
	if err != nil {
		return err
	}

	ownerEmail := s.Getenv("STATUS_OWNER_EMAIL")
	if ownerEmail == "" {
		var hidden int64
		err := s.inTx(ctx, func(q *store.Queries) error {
			var err error
			hidden, err = q.HideAllPublicMonitors(ctx)
			return err
		})
		if err != nil {
			return err
		}
		s.log(fmt.Sprintf("Status publication reconciliation hid %d monitor(s)", hidden))
		return nil
	}
	if !ownerEmailPattern.MatchString(ownerEmail) {
		return errors.New("STATUS_OWNER_EMAIL must be a valid email address")
	}
	if demo := s.Getenv("DEMO_USER_EMAIL"); demo != "" && strings.ToLower(ownerEmail) == strings.ToLower(demo) {
		return errors.New("STATUS_OWNER_EMAIL must be different from DEMO_USER_EMAIL")
	}

	existing, err := store.New(s.DB).GetUserByEmail(ctx, ownerEmail)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if found && (existing.IsDemo || existing.IsActive || existing.Password != DisabledOwnerPassword) {
		return fmt.Errorf("STATUS_OWNER_EMAIL %s already belongs to an account; refusing to take it over", ownerEmail)
	}

	var hidden int64
	err = s.inTx(ctx, func(q *store.Queries) error {
		ownerID := existing.ID
		if !found {
			id, err := q.CreateStatusOwner(ctx, store.CreateStatusOwnerParams{Email: ownerEmail, Password: DisabledOwnerPassword})
			if err != nil {
				return err
			}
			ownerID = id
		}
		seedKeys := make([]string, 0, len(monitors))
		for _, monitor := range monitors {
			seedKey := monitor.seedKey
			if err := q.UpsertSeedMonitor(ctx, store.UpsertSeedMonitorParams{
				Name:        monitor.name,
				Target:      monitor.target,
				Frequency:   monitor.frequency,
				CheckType:   "http",
				CheckConfig: []byte("{}"),
				IsPublic:    true,
				SeedKey:     &seedKey,
				UserID:      ownerID,
			}); err != nil {
				return err
			}
			seedKeys = append(seedKeys, seedKey)
		}
		var err error
		if len(monitors) == 0 {
			hidden, err = q.HideAllPublicMonitors(ctx)
		} else {
			hidden, err = q.HidePublicMonitorsOutsideManifest(ctx, store.HidePublicMonitorsOutsideManifestParams{
				OwnerID: ownerID, SeedKeys: seedKeys,
			})
		}
		return err
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && !found {
			return fmt.Errorf("STATUS_OWNER_EMAIL %s collided with an existing account; refusing to take it over", ownerEmail)
		}
		return err
	}
	s.log(fmt.Sprintf("Status publication reconciliation hid %d monitor(s)", hidden))
	return nil
}

// validateStatusManifest checks every entry before any database access: a non-blank,
// unique seed_key, a non-blank name, a valid public target and, when present, a positive
// integer frequency (default 60).
func validateStatusManifest(entries []any) ([]statusMonitor, error) {
	monitors := make([]statusMonitor, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		monitor, ok := statusEntry(entry, seen)
		if !ok {
			return nil, fmt.Errorf("Invalid status monitor manifest entry: %s", entryLabel(entry)) //nolint:staticcheck // NestJS message
		}
		seen[monitor.seedKey] = true
		monitors = append(monitors, monitor)
	}
	return monitors, nil
}

func statusEntry(entry any, seen map[string]bool) (statusMonitor, bool) {
	fields, ok := entry.(map[string]any)
	if !ok {
		return statusMonitor{}, false
	}
	seedKey, ok := fields["seed_key"].(string)
	if !ok || jsTrim(seedKey) == "" || seen[seedKey] {
		return statusMonitor{}, false
	}
	name, ok := fields["name"].(string)
	if !ok || jsTrim(name) == "" {
		return statusMonitor{}, false
	}
	targetURL, ok := fields["target"].(string)
	if !ok || !target.Valid(targetURL) {
		return statusMonitor{}, false
	}
	frequency := int32(60)
	if raw, present := fields["frequency"]; present {
		number, ok := raw.(json.Number)
		if !ok {
			return statusMonitor{}, false
		}
		value, err := strconv.ParseFloat(string(number), 64)
		// Beyond Number.isInteger(f) && f > 0: the column is a 32-bit integer.
		if err != nil || value != math.Trunc(value) || value <= 0 || value > math.MaxInt32 {
			return statusMonitor{}, false
		}
		frequency = int32(value)
	}
	return statusMonitor{seedKey: seedKey, name: name, target: targetURL, frequency: frequency}, true
}

// entryLabel renders `${monitor?.seed_key ?? 'unknown'}`.
func entryLabel(entry any) string {
	fields, ok := entry.(map[string]any)
	if !ok || fields["seed_key"] == nil {
		return "unknown"
	}
	return jsString(fields["seed_key"])
}

// jsString is JavaScript's String(value) for decoded JSON values.
func jsString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		if f, err := strconv.ParseFloat(string(v), 64); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return string(v)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = jsString(item)
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}
