package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rs/zerolog"

	"chatbridge/internal/relay"
	"chatbridge/internal/web"
)

func seedDataDir(seedDir, dataDir string, log zerolog.Logger) {
	if seedDir == "" || seedDir == dataDir {
		return
	}
	entries, err := os.ReadDir(seedDir)
	if err != nil {
		return
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Warn().Err(err).Str("dir", dataDir).Msg("Failed to create data dir")
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		dst := filepath.Join(dataDir, entry.Name())
		if _, err := os.Stat(dst); err == nil {
			continue // Already exists in persistent volume; never overwrite live ratchet state
		}
		src := filepath.Join(seedDir, entry.Name())
		in, err := os.Open(src)
		if err != nil {
			log.Warn().Err(err).Str("file", src).Msg("Failed to open seed DB")
			continue
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			in.Close()
			log.Warn().Err(err).Str("file", dst).Msg("Failed to create target DB")
			continue
		}
		_, copyErr := io.Copy(out, in)
		in.Close()
		out.Close()
		if copyErr != nil {
			log.Warn().Err(copyErr).Str("file", dst).Msg("Failed to copy seed DB")
			continue
		}
		log.Info().Str("file", entry.Name()).Msg("Seeded initial database into persistent data directory")
	}
}

func main() {
	log := zerolog.New(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.Kitchen}).
		With().
		Timestamp().
		Logger().
		Level(zerolog.InfoLevel)

	wd, _ := os.Getwd()
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(wd, "data")
	}
	if seedDir := os.Getenv("SEED_DATA_DIR"); seedDir != "" {
		seedDataDir(seedDir, dataDir, log)
	}
	forwardsFile := os.Getenv("FORWARDS_FILE")
	if forwardsFile == "" {
		forwardsFile = filepath.Join(wd, "forwards.json")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	hub, err := relay.NewHub(dataDir, forwardsFile, log)
	if err != nil {
		log.Fatal().Err(err).Msg("Failed to initialize relay hub")
	}

	ctx := context.Background()
	if err := hub.StartAll(ctx); err != nil {
		log.Fatal().Err(err).Msg("Failed to start bridges")
	}

	webSrv := web.NewServer(hub)
	httpServer := &http.Server{
		Addr:    ":" + port,
		Handler: webSrv.Handler(),
	}

	go func() {
		log.Info().Str("url", "http://localhost:"+port+"/setup").Msg("Chatbridge control panel ready")
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal().Err(err).Msg("HTTP server failed")
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	log.Info().Str("signal", sig.String()).Msg("Shutting down...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	hub.StopAll()
}
