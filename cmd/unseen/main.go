// Command unseen suggests a few movies of a Plex library that nobody
// watching has seen, to choose one from, on its web page.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // Honors TZ in images without a time zone database.

	"golang.org/x/sync/errgroup"

	"github.com/rrvieira/unseen/internal/config"
	"github.com/rrvieira/unseen/internal/household"
	"github.com/rrvieira/unseen/internal/picker"
	"github.com/rrvieira/unseen/internal/server"
	"github.com/rrvieira/unseen/internal/store"
	"github.com/rrvieira/unseen/web"
)

const (
	listenAddress = ":7881"
	// requestTimeout bounds each request to Plex, plex.tv and IMDb. Reading
	// the details of a hundred movies takes the NAS a few seconds.
	requestTimeout  = 2 * time.Minute
	shutdownTimeout = 10 * time.Second
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "check that the running unseen is healthy and exit")
	flag.Parse()
	if *healthcheck {
		os.Exit(probe())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := listenAndRun(ctx)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "unseen: %v\n", err)
		os.Exit(1)
	}
}

func listenAndRun(ctx context.Context) error {
	ln, err := net.Listen("tcp", listenAddress)
	if err != nil {
		return err
	}
	return run(ctx, os.Getenv, os.Stdout, ln, http.DefaultTransport, web.Assets())
}

// probe asks the unseen running on this host for its health and returns the
// process exit code, so that the binary does the container's health check:
// the image has no curl.
func probe() int {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1" + listenAddress + "/api/health")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// run runs unseen until ctx is done. It reads its configuration with
// getenv, logs to stdout, serves on ln, which it closes, the web UI in
// assets, and sends every outgoing request through transport.
func run(ctx context.Context, getenv func(string) string, stdout io.Writer, ln net.Listener, transport http.RoundTripper, assets fs.FS) error {
	defer ln.Close()

	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	logger.Info("unseen is booting")

	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error("closing database", "error", err)
		}
	}()

	members := &household.Household{Store: db, Logger: logger}
	p := &picker.Picker{Store: db, Logger: logger}
	l := &live{
		store:     db,
		household: members,
		picker:    p,
		http:      &http.Client{Timeout: requestTimeout, Transport: transport},
		logger:    logger,
	}
	if err := l.load(ctx); err != nil {
		return err
	}

	handler, err := server.New(server.Services{
		Picker:    p,
		Household: members,
		Settings:  l,
	}, assets, logger)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		logger.Info("listening", "address", ln.Addr())
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	})
	g.Go(func() error { return p.Run(ctx) })

	if err := g.Wait(); !errors.Is(err, context.Canceled) {
		return err
	}
	logger.Info("unseen stopped")
	return nil
}
