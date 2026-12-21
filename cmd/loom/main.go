package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zaiwuli/Loom/internal/api"
	"github.com/zaiwuli/Loom/internal/config"
	"github.com/zaiwuli/Loom/internal/events"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/web"
)

func main() {
	cfg := config.Load()
	st, err := storage.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open sqlite db: %v", err)
	}
	defer st.Close()

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	bus := events.NewBus()
	srv := api.NewServer(cfg, st, bus, web.DistFS())
	srv.StartBackground(bgCtx)
	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// IdleTimeout only bounds idle keep-alive connections; SSE streams
		// stay busy via 25s server pings, so no WriteTimeout is set.
		IdleTimeout: 60 * time.Second,
	}

	go func() {
		log.Printf("Loom %s listening on %s (single binary, data=%s)", cfg.Version, cfg.ListenAddr, cfg.DataDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("Loom shutting down gracefully...")
	bgCancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	_ = httpSrv.Shutdown(shutCtx)
	srv.StopBackground()
}
