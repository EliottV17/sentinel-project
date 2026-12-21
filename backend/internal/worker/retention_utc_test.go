package worker

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type cutoffRecorder struct{ cutoffs []time.Time }

func (r *cutoffRecorder) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.cutoffs = append(r.cutoffs, args[0].(time.Time))
	return pgconn.NewCommandTag("DELETE 0"), nil
}

// created_at columns are TIMESTAMP holding UTC wall time and pgx sends a time.Time's own
// wall clock for TIMESTAMP, so the cutoff must be in UTC whatever the host time zone is.
func TestRetentionCutoffIsUTCWallTime(t *testing.T) {
	zone := time.FixedZone("UTC-5", -5*60*60)
	now := time.Date(2026, 10, 31, 7, 0, 0, 0, zone) // 12:00 UTC
	rec := &cutoffRecorder{}
	cfg := RetentionConfig{CheckResultDays: 30, AlertDays: 90, BatchSize: 10, MaxBatchesPerPass: 1, DBTimeout: time.Second}

	if err := RunRetentionPass(context.Background(), rec, cfg, func() time.Time { return now }); err != nil {
		t.Fatalf("RunRetentionPass: %v", err)
	}
	want := []time.Time{
		time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC),
	}
	if len(rec.cutoffs) != len(want) {
		t.Fatalf("cutoffs = %v, want %v", rec.cutoffs, want)
	}
	for i, got := range rec.cutoffs {
		if got.Location() != time.UTC || !got.Equal(want[i]) {
			t.Fatalf("cutoff %d = %v (%v), want %v in UTC", i, got, got.Location(), want[i])
		}
	}
}
