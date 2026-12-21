// Command api runs the Sentinel REST API.
//
// Usage:
//
//	api            serve the HTTP API (same as "api serve")
//	api serve      serve the HTTP API on PORT until SIGINT/SIGTERM
//	api migrate    apply pending database migrations (needs only DATABASE_URL)
//	api seed       seed the demo account and the public status monitors
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/api"
	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/database"
	"github.com/EliottV17/sentinel-project/backend/internal/seed"
	"github.com/jackc/pgx/v5/pgxpool"
)

const shutdownTimeout = 10 * time.Second

// HTTP server timeouts: bound slow clients (slowloris headers or bodies, stalled reads of
// responses) and idle keep-alive connections. WriteTimeout stays above the longest
// handler bound (status refresh 10 s, health ping 5 s).
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 15 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv)
	stop()
	if err != nil {
		slog.Error("api failed", "error", err)
		os.Exit(1)
	}
}

// commandName resolves the subcommand; no argument means serve.
func commandName(args []string) (string, error) {
	if len(args) == 0 {
		return "serve", nil
	}
	switch args[0] {
	case "serve", "migrate", "seed":
		return args[0], nil
	}
	return "", fmt.Errorf("unknown command %q (want serve, migrate or seed)", args[0])
}

func run(ctx context.Context, args []string, getenv func(string) string) error {
	command, err := commandName(args)
	if err != nil {
		return err
	}
	switch command {
	case "migrate":
		return migrate(ctx, getenv)
	case "seed":
		return seedDatabase(ctx, getenv)
	default:
		return serve(ctx, getenv)
	}
}

// migrate reads only DATABASE_URL so production API settings never block migrations.
func migrate(ctx context.Context, getenv func(string) string) error {
	databaseURL := strings.TrimSpace(getenv("DATABASE_URL"))
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	if err := database.Migrate(ctx, databaseURL); err != nil {
		return err
	}
	slog.Info("migrations applied")
	return nil
}

func seedDatabase(ctx context.Context, getenv func(string) string) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()
	return seed.Run(ctx, cfg, pool, getenv)
}

// newHTTPServer builds the API server with the timeouts above.
func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}
}

func serve(ctx context.Context, getenv func(string) string) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	server := newHTTPServer(":"+cfg.Port, api.NewServer(cfg, pool))
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	slog.Info("Sentinel API listening", "addr", server.Addr)

	select {
	case err := <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
