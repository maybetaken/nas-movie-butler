package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			os.Exit(healthcheck())
		case "version", "--version":
			fmt.Println("nas-movie-butler", AppVersion)
			return
		}
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := LoadConfig()
	if err != nil {
		slog.Error("invalid configuration", "error", err.Error())
		os.Exit(2)
	}
	if cfg.Version == "" {
		cfg.Version = AppVersion
	}
	if cfg.XunleiFlavor == "ugreen" {
		if cfg.AdminURL == "" {
			cfg.AdminURL = UgreenOrigin(cfg.UgreenBaseURL)
		}
		if cfg.UgreenBaseURL == "" {
			slog.Error("UGREEN_BASE_URL is required for XUNLEI_FLAVOR=ugreen")
			os.Exit(2)
		}
	} else if cfg.XunleiKey == "" {
		slog.Error("XUNLEI_API_KEY is not set")
		os.Exit(2)
	}
	if err := os.MkdirAll(cfg.AppDataDir, 0o700); err != nil {
		slog.Error("cannot create app data directory", "error", err.Error())
		os.Exit(2)
	}

	var x XunleiBackend
	if cfg.XunleiFlavor == "ugreen" {
		x = NewUgreenClient(cfg)
	} else {
		x = NewXunleiClient(cfg.XunleiURL, cfg.XunleiKey, cfg.XunleiHTTPTimeout)
	}
	search := NewSearchEngine(cfg)
	jobs := NewJobManager(cfg, x, search, cfg.AppDataDir)
	follows := NewFollowManager(cfg, x, search, jobs, cfg.AppDataDir)
	handler, err := NewServer(cfg, x, search, jobs, follows)
	if err != nil {
		slog.Error("cannot initialise server", "error", err.Error())
		os.Exit(2)
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		slog.Info("nas-movie-butler started", "listen", cfg.ListenAddr, "version", cfg.Version)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server stopped unexpectedly", "error", err.Error())
			os.Exit(1)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	follows.Shutdown(shutdownCtx)
	jobs.Shutdown(shutdownCtx)
}

// AppVersion is overridden at build time with -ldflags.
var AppVersion = "0.2.0"

func healthcheck() int {
	url := os.Getenv("HEALTHCHECK_URL")
	if url == "" {
		url = "http://127.0.0.1:8080/healthz"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck failed:", err.Error())
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck failed: HTTP", resp.StatusCode)
		return 1
	}
	return 0
}
