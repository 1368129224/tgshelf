package web

import (
	"crypto/rand"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/1368129224/tgshelf/internal/config"
	"github.com/1368129224/tgshelf/internal/naming"
)

// suffixAlphabet is the alphabet of the 6-character suffix appended to organised names
// when the dice is on. It mirrors the browser-side generator in files.html.
const suffixAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// randomSuffix returns "-xxxxxx" with six random lowercase alphanumerics.
func randomSuffix() string {
	out := make([]byte, 7)
	out[0] = '-'
	for i := 1; i < len(out); i++ {
		out[i] = suffixAlphabet[randomInt(len(suffixAlphabet))]
	}
	return string(out)
}

func randomInt(n int) int {
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return int(time.Now().UnixNano()) % n
	}
	return int(b[0]) % n
}

// writeJSON answers with a JSON body. It is the only shape the panel's XHR endpoints
// return, which keeps the "why did my browser show JSON" question answerable by URL.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// handleRate stores the rating of one or more files. stars=0 clears the rating.
func (s *Server) handleRate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	stars, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("stars")))
	if err != nil || stars < 0 || stars > MaxStars {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "星级必须在 0-5 之间"})
		return
	}

	updated := 0
	for _, rel := range r.PostForm["path"] {
		if stateKey(rel) == "" {
			continue
		}
		if err := s.store.SetStars(rel, stars); err != nil {
			s.log.Error("web: saving rating failed", zap.String("path", rel), zap.Error(err))
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存评分失败：" + err.Error()})
			return
		}
		updated++
	}
	if updated == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "没有有效的文件路径"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "stars": stars})
}

// handleWatched marks one or more files as played (or not).
func (s *Server) handleWatched(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	if !r.PostForm.Has("watched") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少 watched 参数"})
		return
	}
	watched := parseBool(r.PostForm.Get("watched"))

	updated := 0
	for _, rel := range r.PostForm["path"] {
		if stateKey(rel) == "" {
			continue
		}
		if err := s.store.SetWatched(rel, watched); err != nil {
			s.log.Error("web: saving watched flag failed", zap.String("path", rel), zap.Error(err))
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存状态失败：" + err.Error()})
			return
		}
		updated++
	}
	if updated == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "没有有效的文件路径"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated, "watched": watched})
}

// parseBool reads the loose boolean spellings an HTML form or a fetch body can carry.
func parseBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes", "y":
		return true
	default:
		return false
	}
}

// organizeOutcome is one file of a batch organise run.
type organizeOutcome struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	Error string `json:"error,omitempty"`
}

// organizeOne moves a single file out of the download root, using the rating saved for it
// (4 stars when unrated) and the tag/name derived from its path.
func (s *Server) organizeOne(rel, sub string, suffix bool) organizeOutcome {
	root, tpl := s.organizeSettings()

	stars := s.store.Get(rel).Stars
	if stars < MinStars || stars > MaxStars {
		stars = 4
	}
	name := defaultOrganizeName(filepath.Base(rel))
	if suffix {
		name += randomSuffix()
	}

	res, err := OrganizeFile(s.downloadRoot(), root, tpl, organizeRequest{
		SourceRel: rel,
		Stars:     stars,
		Tag:       defaultOrganizeTag(rel),
		Name:      name,
		TargetDir: sub,
	})
	if err != nil {
		return organizeOutcome{Path: rel, Error: err.Error()}
	}

	// The file left the download root, so its rating and "watched" flag no longer apply.
	_ = s.store.Forget(rel)
	s.log.Info("web: file organised", zap.String("source", rel), zap.String("dest", res.AbsPath))
	return organizeOutcome{Path: rel, Name: res.Name}
}

// handleOrganizeBatch organises the files listed in the repeated "path" form field.
func (s *Server) handleOrganizeBatch(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	sub := strings.Trim(strings.TrimSpace(r.PostForm.Get("target_subdir")), "/")
	suffix := parseBool(r.PostForm.Get("suffix"))

	var moved, failed []organizeOutcome
	for _, rel := range r.PostForm["path"] {
		rel = strings.Trim(strings.TrimSpace(filepath.ToSlash(rel)), "/")
		if stateKey(rel) == "" {
			failed = append(failed, organizeOutcome{Path: rel, Error: "路径不合法"})
			continue
		}
		out := s.organizeOne(rel, sub, suffix)
		if out.Error != "" {
			failed = append(failed, out)
		} else {
			moved = append(moved, out)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "moved": moved, "failed": failed})
}

// handleOrganizeWatched organises every watched video below an optional directory of the
// download root ("dir", empty means the whole root) into the selected target subdirectory.
func (s *Server) handleOrganizeWatched(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	scope := strings.Trim(strings.TrimSpace(filepath.ToSlash(r.PostForm.Get("dir"))), "/")
	if scope == "." {
		scope = ""
	}
	sub := strings.Trim(strings.TrimSpace(r.PostForm.Get("target_subdir")), "/")
	suffix := parseBool(r.PostForm.Get("suffix"))

	rels, err := s.watchedVideos(scope)
	if err != nil {
		s.log.Error("web: scanning watched files failed", zap.Error(err))
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "扫描已观看文件失败：" + err.Error()})
		return
	}

	var moved, failed []organizeOutcome
	for _, rel := range rels {
		out := s.organizeOne(rel, sub, suffix)
		if out.Error != "" {
			failed = append(failed, out)
		} else {
			moved = append(moved, out)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "scanned": len(rels), "moved": moved, "failed": failed,
	})
}

// watchedVideos lists the played videos below scope (relative to the download root),
// sorted by path so a batch run is reproducible.
func (s *Server) watchedVideos(scope string) ([]string, error) {
	dlRoot := s.downloadRoot()
	base := dlRoot
	if scope != "" {
		var err error
		base, err = naming.SafeJoin(dlRoot, scope)
		if err != nil {
			return nil, err
		}
	}

	states := s.store.All()
	var out []string
	// #nosec G703 -- base is the download root or a naming.SafeJoin result confined to it
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable subtree must not abort the whole scan
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(dlRoot, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !states[rel].Watched || MediaKind(d.Name()) != "video" {
			return nil
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// handleSetOrganizeRoot rewrites [organize] path in the config file, keeping its comments.
// It is the mobile client's "设置整理目标路径".
func (s *Server) handleSetOrganizeRoot(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	path := strings.TrimSpace(r.PostForm.Get("path"))
	if path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "整理目标目录不能为空"})
		return
	}
	if strings.ContainsRune(path, 0) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "路径不合法"})
		return
	}

	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		cfg = config.Default()
	}
	cfg.Organize.Path = path
	if err := config.SaveKeepingComments(s.opts.ConfigPath, cfg); err != nil {
		s.log.Error("web: saving organise root failed", zap.Error(err))
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存失败：" + err.Error()})
		return
	}

	// The panel reports the root that is actually in effect: an explicit override (used by
	// the debug loop) wins over the config file.
	effective, _ := s.organizeSettings()
	s.log.Info("web: organise root updated", zap.String("path", path), zap.String("effective", effective))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": path, "root": effective})
}

// handleMobile renders the phone-sized client: play, rate, organise what has been watched.
func (s *Server) handleMobile(w http.ResponseWriter, r *http.Request) {
	listing, errMsg := s.listing(r)
	root, _ := s.organizeSettings()
	var configured []string
	if cfg, err := config.Load(s.opts.ConfigPath); err == nil {
		configured = cfg.Organize.Targets
	}

	view := mobileView{
		Title:           "手机",
		Root:            s.downloadRoot(),
		Listing:         listing,
		Err:             errMsg,
		OrganizeRoot:    root,
		OrganizeTargets: organizeSubdirs(root, configured),
	}
	s.render(w, http.StatusOK, "mobile.html", view)
}

// mobileView is the data handed to templates/mobile.html.
type mobileView struct {
	Title           string
	Root            string
	Listing         *Listing
	Err             string
	OrganizeRoot    string
	OrganizeTargets []string
}

// listing reads the requested directory and fills in the panel state (rating, watched)
// of every file it contains.
func (s *Server) listing(r *http.Request) (*Listing, string) {
	root := s.downloadRoot()
	listing, err := ListDir(root, r.URL.Query().Get("path"))
	if err != nil {
		// The directory is created by the first download, so "not there yet" is a normal
		// state, not an error page.
		msg := "无法读取目录：" + err.Error()
		if os.IsNotExist(err) {
			msg = "下载目录还不存在（还没有下载任务）"
		}
		return nil, msg
	}

	states := s.store.All()
	for i := range listing.Entries {
		if listing.Entries[i].IsDir {
			continue
		}
		st := states[listing.Entries[i].RelPath]
		listing.Entries[i].Stars = st.Stars
		listing.Entries[i].Watched = st.Watched
	}
	return listing, ""
}
