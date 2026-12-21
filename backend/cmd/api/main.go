// Command api runs the Sentinel REST API.
//
// Usage:
//
//	api            serve the HTTP API (same as "api serve")
//	api migrate    apply pending database migrations
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/database"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("api failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	command := "serve"
	if len(args) > 0 {
		command = args[0]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	switch command {
	case "migrate":
		if err := database.Migrate(ctx, cfg.DatabaseURL); err != nil {
			return err
		}
		slog.Info("migrations applied")
		return nil
	default:
		return fmt.Errorf("unknown command %q (want migrate)", command)
	}
}
