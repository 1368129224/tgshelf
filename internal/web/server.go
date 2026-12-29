package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/1368129224/tgshelf/internal/bot"
	"github.com/1368129224/tgshelf/internal/config"
	"github.com/1368129224/tgshelf/internal/state"
	"go.uber.org/zap"
)

//go:embed assets/index.html
var assetsFS embed.FS

// DefaultAddr is the default listen address (loopback only for safety).
const DefaultAddr = "127.0.0.1:8099"

// DefaultUser is the default HTTP Basic Auth username when a password is set.
const DefaultUser = "admin"

// LiveController exposes optional live bot controls when the dashboard runs inside the
// same process as the Telegram bot (as opposed to -web-only standalone mode).
type LiveController interface {
	LiveProgressSnapshot() map[string]bot.LiveProgress
	CancelTask(ctx context.Context, taskID string) error
	AccountInfo(ctx context.Context) bot.AccountSnapshot
}

// Options configures the web administration server.
type Options struct {
	Addr         string
	Username     string
	Password     string
	AuthPath     string // path to web_auth.json (defaults to <configDir>/web_auth.json)
	ConfigPath   string
	Config       *config.Config
	Store        *state.Store                // nil in -web-only mode (falls back to reading StatePath)
	StatePath    string                      // path to data/state.json (used when Store is nil)
	LogPath      string                      // path to data/tgshelf.log
	DownloadRoot string                      // explicit override for Config.DownloadPath
	WebOnly      bool                        // true when running without the Telegram bot
	Controller   LiveController              // nil in -web-only mode
	ReloadFunc   func(context.Context) error // optional in-process config hot-reload hook
	RestartFunc  func()                      // optional graceful process restart hook
	StartedAt    time.Time
	Logger       *zap.Logger
}

// Server serves the tgshelf admin dashboard and its JSON API.
type Server struct {
	opts             Options
	downloadOverride string
	startedAt        time.Time
	logger           *zap.Logger
	mux              *http.ServeMux
	auth             *authManager

	ctrlMu sync.RWMutex
	ctrl   LiveController

	cfgMu sync.RWMutex
	cfg   *config.Config

	statsMu    sync.Mutex
	statsCache *dirStats
	statsAt    time.Time
	statsTTL   time.Duration

	indexHTML []byte
}

// New constructs a Server ready to serve requests.
func New(opts Options) (*Server, error) {
	if opts.Addr == "" {
		opts.Addr = DefaultAddr
	}
	if opts.Username == "" {
		opts.Username = DefaultUser
	}
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	if opts.StartedAt.IsZero() {
		opts.StartedAt = time.Now()
	}
	downloadOverride := strings.TrimSpace(opts.DownloadRoot)
	if downloadOverride == "" && opts.Config != nil {
		opts.DownloadRoot = opts.Config.DownloadPath
	}
	if opts.StatePath == "" && opts.ConfigPath != "" {
		opts.StatePath = filepath.Join(filepath.Dir(opts.ConfigPath), "data", "state.json")
	}
	if opts.LogPath == "" && opts.ConfigPath != "" {
		opts.LogPath = filepath.Join(filepath.Dir(opts.ConfigPath), "data", "tgshelf.log")
	}
	if opts.AuthPath == "" && opts.ConfigPath != "" {
		opts.AuthPath = filepath.Join(filepath.Dir(opts.ConfigPath), "web_auth.json")
	}

	rawIndex, err := assetsFS.ReadFile("assets/index.html")
	if err != nil {
		return nil, fmt.Errorf("web: read embedded index.html: %w", err)
	}

	var cfgCopy *config.Config
	if opts.Config != nil {
		cp := *opts.Config
		cfgCopy = &cp
	}

	s := &Server{
		opts:             opts,
		downloadOverride: downloadOverride,
		startedAt:        opts.StartedAt,
		logger:           opts.Logger,
		mux:              http.NewServeMux(),
		auth:             newAuthManager(opts.AuthPath, opts.Username, opts.Password),
		ctrl:             opts.Controller,
		cfg:              cfgCopy,
		statsTTL:         15 * time.Second,
		indexHTML:        rawIndex,
	}
	s.registerRoutes()
	return s, nil
}

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="8" fill="#2563eb"/><text x="16" y="21" text-anchor="middle" font-size="14" font-family="sans-serif" font-weight="700" fill="white">TG</text></svg>`

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(faviconSVG))
	})
	s.mux.HandleFunc("GET /api/overview", s.handleOverview)
	s.mux.HandleFunc("GET /api/tasks", s.handleTasks)
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/tasks/purge", s.handlePurgeTasks)
	s.mux.HandleFunc("GET /api/files", s.handleListFiles)
	s.mux.HandleFunc("GET /api/files/download", s.handleDownloadFile)
	s.mux.HandleFunc("GET /api/files/raw", s.handleRawFile)
	s.mux.HandleFunc("DELETE /api/files", s.handleDeleteFile)
	s.mux.HandleFunc("GET /api/logs", s.handleLogs)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handleUpdateConfig)
	s.mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth", s.handleGetAuth)
	s.mux.HandleFunc("POST /api/auth/password", s.handleChangePassword)
	s.mux.HandleFunc("POST /api/system/reload", s.handleSystemReload)
	s.mux.HandleFunc("POST /api/system/restart", s.handleSystemRestart)
}

func isPublicRoute(r *http.Request) bool {
	switch r.URL.Path {
	case "/", "/favicon.ico", "/api/auth/me", "/api/auth/login", "/api/auth/logout":
		return true
	default:
		return false
	}
}

// Handler returns the root http.Handler with security headers and session / Basic Auth.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")

		if !isPublicRoute(r) && !s.authorized(r) {
			if r.Header.Get("X-Requested-With") != "fetch" {
				w.Header().Set("WWW-Authenticate", `Basic realm="tgshelf admin"`)
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusUnauthorized, "登录已失效或未认证，请重新登录")
				return
			}
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) authorized(r *http.Request) bool {
	if !s.auth.enabled() {
		return true
	}
	// Prefer a valid signed session cookie first (so browser login works even if an old Basic header is cached).
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		if s.auth.verifySessionToken(c.Value) {
			return true
		}
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		return false
	}
	return s.auth.verify(user, pass)
}

// SetController atomically replaces the live bot controller (used across hot-reloads).
func (s *Server) SetController(ctrl LiveController) {
	s.ctrlMu.Lock()
	s.ctrl = ctrl
	s.ctrlMu.Unlock()
}

func (s *Server) controller() LiveController {
	s.ctrlMu.RLock()
	ctrl := s.ctrl
	s.ctrlMu.RUnlock()
	return ctrl
}

// SetCurrentConfig updates the server's in-memory configuration snapshot and refreshes cached dir stats.
func (s *Server) SetCurrentConfig(cfg *config.Config) {
	s.setCurrentConfig(cfg)
	s.invalidateDirStats()
}

func (s *Server) currentConfig() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if s.cfg == nil {
		return nil
	}
	cp := *s.cfg
	return &cp
}

func (s *Server) setCurrentConfig(cfg *config.Config) {
	s.cfgMu.Lock()
	if cfg != nil {
		cp := *cfg
		s.cfg = &cp
	}
	s.cfgMu.Unlock()
}

// ListenAndServe binds opts.Addr and serves until ctx is cancelled, then shuts down gracefully.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.opts.Addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", s.opts.Addr, err)
	}

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("admin dashboard listening",
			zap.String("addr", ln.Addr().String()),
			zap.Bool("auth_enabled", s.auth.enabled()),
			zap.Bool("web_only", s.opts.WebOnly),
		)
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case serveErr := <-errCh:
		return serveErr
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.indexHTML)
}

func (s *Server) downloadRoot() string {
	if s.downloadOverride != "" {
		return s.downloadOverride
	}
	if cfg := s.currentConfig(); cfg != nil && strings.TrimSpace(cfg.DownloadPath) != "" {
		return strings.TrimSpace(cfg.DownloadPath)
	}
	return strings.TrimSpace(s.opts.DownloadRoot)
}

func (s *Server) readTasksAndEntities() ([]state.Task, []state.Entity, error) {
	if s.opts.Store != nil {
		return s.opts.Store.AllTasks(), s.opts.Store.AllEntities(), nil
	}
	if s.opts.StatePath == "" {
		return nil, nil, nil
	}
	return state.ReadSnapshot(s.opts.StatePath)
}

func (s *Server) sessionExists() bool {
	cfg := s.currentConfig()
	if cfg == nil || s.opts.ConfigPath == "" {
		return false
	}
	sess := strings.TrimSpace(cfg.Telegram.Session)
	if sess == "" {
		sess = "data/session.json"
	}
	if !filepath.IsAbs(sess) {
		sess = filepath.Join(filepath.Dir(s.opts.ConfigPath), sess)
	}
	_, err := os.Stat(sess)
	return err == nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func maskProxyURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "未配置"
	}
	scheme, rest, hasScheme := strings.Cut(v, "://")
	if strings.Contains(v, "@") {
		if !hasScheme || rest == "" {
			return "***"
		}
		host := rest[strings.LastIndex(rest, "@")+1:]
		return scheme + "://***@" + host
	}
	if hasScheme {
		return scheme + "://***"
	}
	return "***"
}
