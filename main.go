package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/RNZ01/palworld-server-dashboard/internal/server"
)

//go:embed all:out
var embeddedFrontend embed.FS

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local server health and exit")
	flag.Parse()

	server.LoadDotEnv(".env")
	cfg := server.LoadConfig()

	if *healthcheck {
		os.Exit(runHealthcheck(cfg.Port))
	}

	frontendFS, err := fs.Sub(embeddedFrontend, "out")
	if err != nil {
		log.Fatalf("failed to load embedded frontend: %v", err)
	}

	srv := server.New(cfg, frontendFS)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if !cfg.DemoMode {
		if cfg.FpsSamplerEnabled {
			go server.RunFpsSampler(ctx, cfg, srv.PalworldClient())
		}
		if cfg.PlayerActivityEnabled {
			go server.RunPlayerActivitySampler(ctx, cfg, srv.PalworldClient())
		}
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("palworld-server-dashboard listening on http://%s (demo=%v)", cfg.ListenAddr(), cfg.DemoMode)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server error: %v", err)
	}
}

func runHealthcheck(port string) int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%s/api/demo-mode", port))
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 1
	}
	return 0
}
