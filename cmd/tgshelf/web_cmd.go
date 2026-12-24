// Web management panel wiring: the -web / -web-only CLI modes.
//
// The panel itself lives in internal/web; this file only translates CLI flags into an
// http.Server and ties its lifetime to the process context.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/1368129224/tgshelf/internal/web"
)

// serveWeb runs the management panel until ctx is cancelled.
//
// It is shared by both modes:
//   - -web: the panel runs next to the bot in the same process (same config file, so the
//     panel and the bot never disagree about the path);
//   - -web-only: the panel runs alone, which is what you want when the bot already runs
//     in a container and you only need to edit its config from a browser.
func serveWeb(ctx context.Context, configPath, addr, user, password, downloadRoot string, logger *zap.Logger) error {
	panel, err := web.New(web.Options{
		ConfigPath:   configPath,
		User:         user,
		Password:     password,
		DownloadRoot: downloadRoot,
		Logger:       logger,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           panel.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("web panel listening",
			zap.String("addr", addr),
			zap.Bool("auth", password != ""),
			zap.String("config_path", configPath),
		)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		// Graceful shutdown: give in-flight requests (a config save, a file download) a
		// moment to finish before the process exits.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Warn("web panel shutdown", zap.Error(err))
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("web panel: %w", err)
	}
}

// runWebOnly is the -web-only mode: serve the panel and nothing else.
//
// The config is deliberately NOT validated here: the panel exists precisely to fix a
// config that does not load or does not validate yet, so refusing to start on a broken
// config would make the feature useless in the one situation it is needed most.
func runWebOnly(configPath, addr, user, password, downloadRoot string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger, err := zap.NewDevelopment()
	if err != nil {
		return fmt.Errorf("build logger: %w", err)
	}
	defer func() { _ = logger.Sync() }()

	fmt.Printf("tgshelf web panel: http://%s (config: %s)\n", addr, configPath)
	return serveWeb(ctx, configPath, addr, user, password, downloadRoot, logger)
}

// startWebPanel launches the panel in the background for the -web mode and returns
// immediately. A failure (port already in use, bad template) is logged and does not stop
// the bot: the Telegram side keeps working.
func startWebPanel(ctx context.Context, configPath, addr, user, password, downloadRoot string, logger *zap.Logger) {
	go func() {
		if err := serveWeb(ctx, configPath, addr, user, password, downloadRoot, logger); err != nil {
			logger.Warn("web panel stopped", zap.Error(err))
		}
	}()
}

// webAddr resolves the listen address: explicit flag > TGSHELF_WEB_ADDR > default.
func webAddr(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	if env := envOr("TGSHELF_WEB_ADDR", ""); env != "" {
		return env
	}
	return "127.0.0.1:8099"
}

// webPassword resolves the basic auth password: explicit flag > TGSHELF_WEB_PASSWORD.
// An empty password disables authentication, which is why the default listen address is
// loopback-only.
func webPassword(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	return envOr("TGSHELF_WEB_PASSWORD", "")
}

// webDownloadRoot resolves the directory override: explicit flag > TGSHELF_WEB_DOWNLOAD >
// empty (use the config's download_path).
func webDownloadRoot(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	return envOr("TGSHELF_WEB_DOWNLOAD", "")
}

// envOr returns the value of an environment variable or a fallback.
func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}
