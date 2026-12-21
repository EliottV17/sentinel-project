// Package seed creates the demo account, its monitors and the public status monitors
// (ported from the NestJS seed in task T3).
package seed

import (
	"context"
	"errors"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run seeds the database. Placeholder until task T3 ports the NestJS seed.
func Run(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, getenv func(string) string) error {
	return errors.New("seed not implemented")
}
