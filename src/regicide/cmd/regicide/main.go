// Command regicide serves the Regicide web UI and API.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"regicide/server"
)

func main() {
	logger := log.New(os.Stdout, "regicide ", log.LstdFlags|log.Lmsgprefix)
	addr := flag.String("addr", ":8123", "listen address (host:port)")
	dataDir := flag.String("data", "data", "directory for session and leaderboard data")
	webDir := flag.String("web", "", "serve UI from this directory instead of the embedded copy (development)")
	trustProxy := flag.Bool("trust-proxy", os.Getenv("TRUST_PROXY") == "1",
		"trust X-Forwarded-For from a reverse proxy (set when running behind cloudflared/nginx)")
	botFill := flag.Duration("botfill", 0,
		"grace before a silent seat gets a bot (default 60s; browser checks set it short)")
	envFile := flag.String("env", "",
		"optional .env to load before reading the sign-in config (mode 600, outside the repo)")
	flag.Parse()

	// The sign-in config lives in the operator's environment file, not in the tree (no secrets in
	// a repo). Loading it here keeps every secret out of flags and out of `ps`.
	if *envFile != "" {
		if err := loadEnvFile(*envFile); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				logger.Fatalf("env %s: %v", *envFile, err)
			}
			// A missing file is the normal state before the operator supplies credentials, so it
			// is a note, not a crash: staging has to run (with the fake provider) either way.
			logger.Printf("env %s: not found, sign-in config comes from the environment", *envFile)
		}
	}

	srv, err := server.New(server.Options{
		DataDir: *dataDir, WebDir: *webDir, Logger: logger,
		TrustProxy: *trustProxy, BotFillAfter: *botFill,
		Auth: server.EnvAuthConfig(),
	})
	if err != nil {
		logger.Fatalf("setup: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          logger,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Idle-session GC and orphan-file pruning run in the background; without this
	// call data/sessions/ grew forever.
	srv.StartBackground(ctx.Done())

	go func() {
		logger.Printf("listening on %s (version %s, data %s)", *addr, server.Version, *dataDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	logger.Print("shutdown requested")

	// A live stream only returns when the stream ends (up to the ten-minute soft
	// life), so Shutdown alone would time out and os.Exit would then skip the flush.
	// End the streams first, then drain the write queues on every path.
	srv.CloseStreams()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	shutdownErr := httpSrv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		logger.Printf("shutdown: %v", shutdownErr)
	}
	// Writes are queued per session; drain them before exiting so the game log on
	// disk is the game that was played.
	srv.FlushWrites()
	if shutdownErr != nil {
		os.Exit(1)
	}
	logger.Print("stopped cleanly")
}

// loadEnvFile reads KEY=value lines into the environment. It exists so the sign-in secrets can live
// in one mode-600 file outside the tree, the same shape the rest of the host uses, without a shell
// wrapper that would put them in `ps`. Comments and blank lines are ignored; quotes are stripped.
func loadEnvFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		value = strings.Trim(value, `"'`)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue // an explicit environment wins over the file
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	return nil
}
