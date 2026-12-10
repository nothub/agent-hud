// Command agent-hud serves a dashboard of Claude Code token usage per project,
// skill, subagent type, and model.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"agent-hud/internal/ingest"
)

//go:embed USAGE.txt
var usage string

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "help":
		fmt.Print(usage)
	case "version":
		fmt.Println(version)
	case "serve":
		if err := serve(os.Args[2:]); err != nil {
			slog.Error("serve failed", "err", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

func serve(args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("finding home: %w", err)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	addr := fs.String("addr", "127.0.0.1:7878", "")
	source := fs.String("source", defaultSource(home), "")
	data := fs.String("data", defaultData(home), "")
	interval := fs.Duration("interval", 10*time.Second, "")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if err := os.MkdirAll(*data, 0o700); err != nil {
		return fmt.Errorf("creating data dir: %w", err)
	}
	store, err := ingest.OpenStore(filepath.Join(*data, "records.jsonl"))
	if err != nil {
		return err
	}
	defer store.Close()
	scanner, err := ingest.NewScanner(*source, home, filepath.Join(*data, "offsets.json"), store)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	scanDone := make(chan struct{})
	go func() {
		scanner.Run(ctx, *interval)
		close(scanDone)
	}()

	srv := &http.Server{
		Addr:              *addr,
		Handler:           newHandler(store, *source),
		ReadHeaderTimeout: 10 * time.Second,
		// Event streams only end when their request context does.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	slog.Info("listening", "addr", *addr, "source", *source, "data", *data)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listening: %w", err)
	}
	<-scanDone
	return nil
}

func defaultSource(home string) string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	return filepath.Join(home, ".claude", "projects")
}

func defaultData(home string) string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "agent-hud")
	}
	return filepath.Join(home, ".local", "share", "agent-hud")
}
