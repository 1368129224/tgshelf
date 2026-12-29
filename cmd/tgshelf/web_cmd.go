package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/1368129224/tgshelf/internal/config"
	"github.com/1368129224/tgshelf/internal/logging"
	"github.com/1368129224/tgshelf/internal/web"
	"go.uber.org/zap"
)

type webFlags struct {
	enabled  bool
	only     bool
	addr     string
	user     string
	password string
	download string
}

func registerWebFlags(fset *flag.FlagSet) *webFlags {
	wf := &webFlags{}
	fset.BoolVar(&wf.enabled, "web", false, "enable the built-in admin dashboard alongside the Telegram bot")
	fset.BoolVar(&wf.only, "web-only", false, "run only the admin dashboard without starting the Telegram bot")
	fset.StringVar(&wf.addr, "web-addr", web.DefaultAddr, "admin dashboard listen address (env TGSHELF_WEB_ADDR)")
	fset.StringVar(&wf.user, "web-user", web.DefaultUser, "admin dashboard HTTP Basic Auth username (env TGSHELF_WEB_USER)")
	fset.StringVar(&wf.password, "web-password", "", "admin dashboard HTTP Basic Auth password (env TGSHELF_WEB_PASSWORD)")
	fset.StringVar(&wf.download, "web-download", "", "override download directory shown in the admin dashboard (env TGSHELF_WEB_DOWNLOAD)")
	return wf
}

func resolveWebFlags(fset *flag.FlagSet, wf *webFlags) {
	explicit := map[string]bool{}
	fset.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})
	if !explicit["web-addr"] {
		if v := strings.TrimSpace(os.Getenv("TGSHELF_WEB_ADDR")); v != "" {
			wf.addr = v
		}
	}
	if !explicit["web-user"] {
		if v := strings.TrimSpace(os.Getenv("TGSHELF_WEB_USER")); v != "" {
			wf.user = v
		}
	}
	if !explicit["web-password"] {
		if v := os.Getenv("TGSHELF_WEB_PASSWORD"); v != "" {
			wf.password = v
		}
	}
	if !explicit["web-download"] {
		if v := strings.TrimSpace(os.Getenv("TGSHELF_WEB_DOWNLOAD")); v != "" {
			wf.download = v
		}
	}
}

func runWebOnly(ctx context.Context, configPath string, wf *webFlags) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		if !errors.Is(err, config.ErrNotExist) || wf.download == "" {
			return fmt.Errorf("load config: %w", err)
		}
		cfg = &config.Config{DownloadPath: wf.download}
	}

	dataDir := dataDirOf(configPath)
	logger, _, lerr := logging.New(logging.Options{
		Debug:   cfg.Debug,
		Secrets: []string{cfg.BotToken, cfg.Telegram.APIHash, wf.password},
	})
	if lerr != nil {
		logger = zap.NewNop()
	}
	defer func() { _ = logger.Sync() }()

	if wf.password == "" {
		logger.Warn("admin dashboard started without HTTP Basic Auth password (-web-password / TGSHELF_WEB_PASSWORD)")
	}

	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	var srv *web.Server
	reloadFn := func(_ context.Context) error {
		nextCfg, lerr := config.Load(configPath)
		if lerr != nil {
			return lerr
		}
		if verr := nextCfg.Validate(); verr != nil {
			return verr
		}
		if srv != nil {
			srv.SetCurrentConfig(nextCfg)
		}
		return nil
	}

	srv, err = web.New(web.Options{
		Addr:         wf.addr,
		Username:     wf.user,
		Password:     wf.password,
		ConfigPath:   configPath,
		Config:       cfg,
		StatePath:    filepath.Join(dataDir, "state.json"),
		LogPath:      filepath.Join(dataDir, "tgshelf.log"),
		DownloadRoot: wf.download,
		WebOnly:      true,
		ReloadFunc:   reloadFn,
		RestartFunc:  runCancel,
		StartedAt:    time.Now(),
		Logger:       logger,
	})
	if err != nil {
		return err
	}
	return srv.ListenAndServe(runCtx)
}
