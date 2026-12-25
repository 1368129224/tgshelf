package web

import (
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/1368129224/tgshelf/internal/config"
)

// templateFS holds the panel's HTML. Embedding keeps the binary self-contained: no
// asset directory to ship, no build step, no external CDN at runtime.
//
//go:embed templates/*.html
var templateFS embed.FS

// Options configures the panel.
type Options struct {
	// ConfigPath is the TOML file the panel reads and rewrites (required).
	ConfigPath string
	// User and Password enable HTTP basic auth when Password is non-empty. Empty means
	// the panel is unauthenticated, which is why the default listen address is loopback.
	User     string
	Password string
	// DownloadRoot overrides the directory the file browser shows. Empty means "use the
	// config's download_path" (resolved against the process working directory, exactly as
	// the download kernel does). It exists for the -web-only mode, which often runs on the
	// host while the config still holds the container path (e.g. /downloads).
	DownloadRoot string
	// OrganizeRoot overrides the target directory of the "整理" action. Empty means "use
	// the config's organize.path".
	OrganizeRoot string
	// StatePath is the JSON file holding the panel's per-file state (ratings and the
	// "watched" flag). Empty means "<dir of ConfigPath>/panel_state.json".
	StatePath string
	// Logger receives request errors; nil means no logging.
	Logger *zap.Logger
}

// Server is the management panel: a config editor plus a browser for the download root.
type Server struct {
	opts  Options
	log   *zap.Logger
	mux   *http.ServeMux
	tmpl  *template.Template
	store *stateStore
}

// New builds the panel and its routes.
func New(opts Options) (*Server, error) {
	if strings.TrimSpace(opts.ConfigPath) == "" {
		return nil, errors.New("web: Options.ConfigPath is required")
	}
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}

	tmpl, err := template.New("panel").Funcs(template.FuncMap{
		"bytes":   formatBytes,
		"time":    formatTime,
		"lines":   joinLines,
		"intlist": joinInts,
		// The file list prefills the organise form client-side, so the server computes the
		// default tag/title once per row instead of duplicating the rules in JavaScript.
		"orgName": defaultOrganizeName,
		"orgTag":  defaultOrganizeTag,
		"ext":     filepath.Ext,
		// Layout helpers: they keep the navigation markup free of conditional attributes.
		"navClass":  navClass,
		"mainClass": mainClass,
		"stars":     starInputs,
		"starText":  starText,
	}).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("web: parse templates: %w", err)
	}

	statePath := strings.TrimSpace(opts.StatePath)
	if statePath == "" {
		statePath = filepath.Join(filepath.Dir(opts.ConfigPath), DefaultStateFile)
	}

	s := &Server{
		opts:  opts,
		log:   log,
		mux:   http.NewServeMux(),
		tmpl:  tmpl,
		store: newStateStore(statePath),
	}
	s.routes()
	return s, nil
}

// Handler returns the HTTP handler, basic auth included.
func (s *Server) Handler() http.Handler {
	protected := http.Handler(s.mux)
	if s.opts.Password != "" {
		protected = s.requireAuth(s.mux)
	}

	// The installability assets carry no user data, and browsers fetch them without the
	// credentials of the page URL, so they must not sit behind basic auth: a 401 here
	// would silently make the phone client non-installable.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/manifest.webmanifest",
			r.URL.Path == "/sw.js",
			r.URL.Path == "/favicon.ico",
			strings.HasPrefix(r.URL.Path, "/icons/"):
			s.mux.ServeHTTP(w, r)
		default:
			protected.ServeHTTP(w, r)
		}
	})
}

// routes registers the panel's endpoints. Go 1.22 patterns ("GET /config") keep the
// routing table readable without pulling in a router dependency.
func (s *Server) routes() {
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /config", s.handleConfigGet)
	s.mux.HandleFunc("POST /config", s.handleConfigPost)
	s.mux.HandleFunc("GET /files", s.handleFiles)
	s.mux.HandleFunc("GET /files/download", s.handleDownload)
	s.mux.HandleFunc("GET /files/raw", s.handleRaw)
	s.mux.HandleFunc("GET /files/play", s.handlePlay)
	s.mux.HandleFunc("GET /files/organize", s.handleOrganizeGet)
	s.mux.HandleFunc("POST /files/organize", s.handleOrganizePost)
	s.mux.HandleFunc("POST /files/delete", s.handleDeleteFile)
	s.mux.HandleFunc("GET /files/check", s.handleOrganizeCheck)
	s.mux.HandleFunc("POST /files/targets", s.handleAddOrganizeTarget)
	s.mux.HandleFunc("GET /files/targets", s.handleListOrganizeTargets)
	// Per-file state: rating and "already played".
	s.mux.HandleFunc("POST /files/rate", s.handleRate)
	s.mux.HandleFunc("POST /files/watched", s.handleWatched)
	// Batch organising.
	s.mux.HandleFunc("POST /files/organize-batch", s.handleOrganizeBatch)
	s.mux.HandleFunc("POST /files/organize-watched", s.handleOrganizeWatched)
	s.mux.HandleFunc("POST /files/organize-root", s.handleSetOrganizeRoot)
	// The phone-sized client and the assets that make it installable.
	s.mux.HandleFunc("GET /m", s.handleMobile)
	s.mux.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	s.mux.HandleFunc("GET /sw.js", s.handleServiceWorker)
	s.mux.HandleFunc("GET /icons/{name}", s.handleIcon)
	s.mux.HandleFunc("GET /favicon.ico", s.handleFavicon)
}

// requireAuth wraps h with HTTP basic auth. Comparison is constant-time so a wrong
// password cannot be recovered by timing.
func (s *Server) requireAuth(h http.Handler) http.Handler {
	user := s.opts.User
	if user == "" {
		user = "admin"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(s.opts.Password)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="tgshelf", charset="UTF-8"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// handleIndex sends the browser to the config page (the panel has no dashboard yet).
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/config", http.StatusSeeOther)
}

// configView is the data handed to templates/config.html.
type configView struct {
	Title          string
	ConfigPath     string
	Cfg            *config.Config
	Errors         []string
	Saved          bool
	Tags           string
	Include        string
	Exclude        string
	Kinds          string
	Targets        string
	AllowedUserIDs string
	AdminUserIDs   string
}

// handleConfigGet renders the config form prefilled with the file's current values.
func (s *Server) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		// A missing or broken file is not fatal for the panel: start from the built-in
		// defaults so the user can fix it in the form instead of editing the file by hand.
		s.log.Warn("web: loading config failed, showing defaults", zap.Error(err))
		cfg = config.Default()
		s.renderConfig(w, r, cfg, []string{fmt.Sprintf("无法读取配置文件：%v", err)}, false)
		return
	}
	s.renderConfig(w, r, cfg, nil, r.URL.Query().Get("saved") == "1")
}

// handleConfigPost validates the submitted form and writes it back into the TOML file,
// keeping the file's comments (see config.SaveKeepingComments).
func (s *Server) handleConfigPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}

	base := config.Default()
	if cur, err := config.Load(s.opts.ConfigPath); err == nil {
		base = cur
	}

	cfg, errs := applyConfigForm(base, r.PostForm)
	if len(errs) == 0 {
		if err := cfg.Validate(); err != nil {
			errs = append(errs, splitValidationErrors(err)...)
		}
	}
	if len(errs) > 0 {
		s.renderConfig(w, r, cfg, errs, false)
		return
	}

	if err := config.SaveKeepingComments(s.opts.ConfigPath, cfg); err != nil {
		s.log.Error("web: saving config failed", zap.Error(err))
		s.renderConfig(w, r, cfg, []string{fmt.Sprintf("保存失败：%v", err)}, false)
		return
	}

	s.log.Info("web: config saved", zap.String("path", s.opts.ConfigPath))
	http.Redirect(w, r, "/config?saved=1", http.StatusSeeOther)
}

// renderConfig renders the config page with the given state.
func (s *Server) renderConfig(w http.ResponseWriter, r *http.Request, cfg *config.Config, errs []string, saved bool) {
	view := configView{
		Title:          "配置",
		ConfigPath:     s.opts.ConfigPath,
		Cfg:            cfg,
		Errors:         errs,
		Saved:          saved,
		Tags:           strings.Join(cfg.Tags, "\n"),
		Include:        strings.Join(cfg.Download.Include, "\n"),
		Exclude:        strings.Join(cfg.Download.Exclude, "\n"),
		Kinds:          strings.Join(cfg.Download.Kinds, "\n"),
		Targets:        strings.Join(cfg.Organize.Targets, "\n"),
		AllowedUserIDs: joinInts(cfg.Bot.AllowedUserIDs),
		AdminUserIDs:   joinInts(cfg.Bot.AdminUserIDs),
	}
	s.render(w, http.StatusOK, "config.html", view)
}

// filesView is the data handed to templates/files.html.
type filesView struct {
	Title            string
	Root             string
	Listing          *Listing
	Err              string
	Moved            string   // name of the file just organised, for the success toast
	OrganizeRoot     string   // where the organise action moves files to
	OrganizeTargets  []string // subdirectories under OrganizeRoot
	OrganizeTemplate string   // naming rule, mirrored by the browser for the live preview
}

// organizeSubdirs collects the persisted subdirectories under the organise root and
// the directories currently present on disk, without ever leaving the root.
func organizeSubdirs(root string, configured []string) []string {
	seen := map[string]bool{"": true}
	var out []string
	add := func(rel string) {
		rel = strings.Trim(strings.TrimSpace(filepath.ToSlash(rel)), "/")
		if rel == "" || rel == "." || seen[rel] {
			return
		}
		if strings.Contains(rel, "..") || strings.Contains(rel, `\`) || strings.ContainsRune(rel, 0) || filepath.IsAbs(rel) {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	for _, s := range configured {
		add(s)
	}
	entries, err := os.ReadDir(root)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				add(e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// handleFiles renders the download directory browser.
func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	root := s.downloadRoot()
	organizeRoot, organizeTpl := s.organizeSettings()
	var configuredTargets []string
	if cfg, err := config.Load(s.opts.ConfigPath); err == nil {
		configuredTargets = cfg.Organize.Targets
	}
	targets := organizeSubdirs(organizeRoot, configuredTargets)

	listing, errMsg := s.listing(r)
	if listing == nil {
		s.render(w, http.StatusOK, "files.html", filesView{
			Title: "文件", Root: root, Err: errMsg,
			OrganizeRoot: organizeRoot, OrganizeTargets: targets, OrganizeTemplate: organizeTpl,
		})
		return
	}

	s.render(w, http.StatusOK, "files.html", filesView{
		Title: "文件", Root: root, Listing: listing,
		Moved:            r.URL.Query().Get("moved"),
		OrganizeRoot:     organizeRoot,
		OrganizeTargets:  targets,
		OrganizeTemplate: organizeTpl,
	})
}

// handleDownload streams one file from the download root. It uses http.ServeContent, so
// range requests (resumable downloads, video seeking) work out of the box.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	f, info, err := OpenDownload(s.downloadRoot(), rel)
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, errNotDir) {
			status = http.StatusBadRequest
		}
		http.Error(w, "not found", status)
		return
	}
	defer func() { _ = f.Close() }()

	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="%s"`, sanitizeHeaderFilename(info.Name())))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// downloadRoot returns the directory the browser lists: the explicit override, or the
// download_path currently in the config file. The config is re-read on every request so
// the browser follows an edit without restarting the panel.
func (s *Server) downloadRoot() string {
	if root := strings.TrimSpace(s.opts.DownloadRoot); root != "" {
		return root
	}
	if cfg, err := config.Load(s.opts.ConfigPath); err == nil {
		if p := strings.TrimSpace(cfg.DownloadPath); p != "" {
			return p
		}
	}
	return config.Default().DownloadPath
}

// render writes one template, logging a failure instead of swallowing it.
func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		s.log.Error("web: render template", zap.String("template", name), zap.Error(err))
	}
}

// splitValidationErrors turns the aggregated Validate error into one line per problem.
// Validate joins messages with "; ", which reads poorly in an HTML list.
func splitValidationErrors(err error) []string {
	parts := strings.Split(err.Error(), "; ")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = append(out, err.Error())
	}
	return out
}

// sanitizeHeaderFilename keeps a file name safe for a Content-Disposition header: quotes,
// backslashes and control characters are dropped so the header cannot be broken out of.
func sanitizeHeaderFilename(name string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r < 0x20, r == 0x7f, r == '"', r == '\\', r == '/', r == ';':
			return '_'
		default:
			return r
		}
	}, name)
	if clean == "" {
		return "download"
	}
	return clean
}

// --- template helpers ---

// formatBytes renders a byte count in a compact human-readable form.
func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// formatTime renders a modification time in the panel's local time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// joinLines renders a string slice as one value per line (for textareas).
func joinLines(items []string) string {
	return strings.Join(items, "\n")
}

// joinInts renders an int64 slice as comma-separated text.
func joinInts(items []int64) string {
	if len(items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, v := range items {
		parts = append(parts, strconv.FormatInt(v, 10))
	}
	return strings.Join(parts, ", ")
}

// navClass marks the navigation entry of the current page.
func navClass(title, want string) string {
	if title == want {
		return "active"
	}
	return ""
}

// mainClass widens <main> for the file workspace, which uses the whole viewport.
// mainClass picks the <main> layout: the file workspace and the config editor both use the
// whole viewport instead of a narrow centred column.
func mainClass(title string) string {
	switch title {
	case "文件":
		return "wide"
	case "配置":
		return "cfg"
	case "手机":
		return "app"
	default:
		return ""
	}
}

// starText renders a rating as filled and hollow stars for a list row.
func starText(n int) string {
	if n < MinStars || n > MaxStars {
		return ""
	}
	return strings.Repeat("★", n) + strings.Repeat("☆", MaxStars-n)
}

// starInputs renders the rating radios of the organise form.
//
// The markup is built here instead of in the template because a conditional "checked"
// attribute cannot be expressed without duplicating the whole tag. The radios come in
// descending order: the CSS lays them out with row-reverse so that "input:checked ~ label"
// fills the stars to the left of the selected one.
func starInputs(prefix string, selected int) template.HTML {
	// The prefix is written into an id/for attribute and the result is injected as raw
	// HTML, so anything that is not a plain identifier is dropped rather than escaped.
	if !safeIDPrefix.MatchString(prefix) {
		prefix = "star"
	}

	var sb strings.Builder
	for n := MaxStars; n >= MinStars; n-- {
		checked := ""
		if n == selected {
			checked = " checked"
		}
		fmt.Fprintf(&sb,
			`<input type="radio" name="stars" id="%s%d" value="%d"%s>`+
				`<label for="%s%d" title="%d 星">★</label>`,
			prefix, n, n, checked, prefix, n, n)
	}
	return template.HTML(sb.String()) // #nosec G203 -- prefix is validated, the rest are ints
}

// safeIDPrefix matches the HTML id prefixes starInputs accepts.
var safeIDPrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
