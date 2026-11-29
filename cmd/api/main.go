// Command api serves the public route and the probe route.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/andrewoliveira/url-shortener/internal/config"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg := config.Load()

	api := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiRouter(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ops := &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           opsRouter(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	for _, s := range []*http.Server{api, ops} {
		go func() {
			slog.Info("listening", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("server failed", "addr", s.Addr, "err", err)
				os.Exit(1)
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range []*http.Server{api, ops} {
		if err := s.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutdown failed", "addr", s.Addr, "err", err)
		}
	}
}

// apiRouter: public API. Only a placeholder for now.
func apiRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"service":"url-shortener"}`))
	})
	return r
}

// opsRouter: internal port (probes, later /metrics).
func opsRouter() http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	})
	return r
}
