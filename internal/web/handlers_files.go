package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"

	"github.com/1368129224/tgshelf/internal/config"
	"github.com/1368129224/tgshelf/internal/naming"
)

// playView is the data handed to templates/play.html.
type playView struct {
	Title   string
	Name    string
	RelPath string
	DirRel  string // directory the file lives in, for the "back" link
	Kind    string // "video" or "audio"
	Size    int64
	ModTime string
}

// handleRaw streams a file inline so <video>/<audio> can play it. Unlike
// /files/download it sets Content-Disposition: inline, and it pins the MIME type for the
// formats the browser has to decode. Range requests work through http.ServeContent, which
// is what makes seeking and resumable playback work.
func (s *Server) handleRaw(w http.ResponseWriter, r *http.Request) {
	f, info, err := OpenDownload(s.downloadRoot(), r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer func() { _ = f.Close() }()

	if ct := ContentTypeFor(info.Name()); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`inline; filename="%s"`, sanitizeHeaderFilename(info.Name())))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// handlePlay renders the playback page: a <video> or <audio> element pointing at
// /files/raw, plus a download link for when the browser cannot decode the container.
func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimSpace(r.URL.Query().Get("path")), "/")

	f, info, err := OpenDownload(s.downloadRoot(), rel)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	_ = f.Close()

	kind := MediaKind(info.Name())
	if kind == "" {
		// Not a playable media file: send the user back to the directory listing.
		http.Redirect(w, r, "/files?path="+url.QueryEscape(dirOf(rel)), http.StatusSeeOther)
		return
	}

	s.render(w, http.StatusOK, "play.html", playView{
		Title:   info.Name(),
		Name:    info.Name(),
		RelPath: rel,
		DirRel:  dirOf(rel),
		Kind:    kind,
		Size:    info.Size(),
		ModTime: formatTime(info.ModTime()),
	})
}

// dirOf returns the directory part of a "/"-separated relative path ("" at the root).
func dirOf(rel string) string {
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir == "." || dir == "/" {
		return ""
	}
	return strings.Trim(dir, "/")
}

// organizeView is the data handed to templates/organize.html.
type organizeView struct {
	Title     string
	SourceRel string
	DirRel    string
	Name      string
	Tag       string
	Stars     int
	Ext       string // original extension, appended to the rendered name
	DestRoot  string
	Template  string
	Size      int64
	Errors    []string
}

// handleOrganizeGet renders the "整理" form prefilled from the file name and its
// directory: tag = the tag folder the file sits in, name = the original name with the
// "<dialogID>_<messageID>_" prefix stripped.
func (s *Server) handleOrganizeGet(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimSpace(r.URL.Query().Get("path")), "/")

	f, info, err := OpenDownload(s.downloadRoot(), rel)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	_ = f.Close()

	s.renderOrganize(w, r, organizeView{
		SourceRel: rel,
		DirRel:    dirOf(rel),
		Tag:       defaultOrganizeTag(rel),
		Name:      defaultOrganizeName(info.Name()),
		Stars:     4,
		Size:      info.Size(),
		Ext:       filepath.Ext(info.Name()),
	}, nil)
}

// handleOrganizePost performs the rename+move and sends the user back to the directory
// listing with a success banner.
func (s *Server) handleOrganizePost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}

	rel := strings.Trim(strings.TrimSpace(r.PostForm.Get("path")), "/")
	tag := r.PostForm.Get("tag")
	name := r.PostForm.Get("name")

	view := organizeView{
		SourceRel: rel,
		DirRel:    dirOf(rel),
		Tag:       tag,
		Name:      name,
		Stars:     4,
	}
	if f, info, err := OpenDownload(s.downloadRoot(), rel); err == nil {
		view.Size = info.Size()
		view.Ext = filepath.Ext(info.Name())
		_ = f.Close()
	}

	stars, serr := parseStars(r.PostForm.Get("stars"))
	if serr != nil {
		view.Errors = append(view.Errors, serr.Error())
		s.renderOrganize(w, r, view, view.Errors)
		return
	}
	view.Stars = stars

	organizeRoot, tpl := s.organizeSettings()
	res, err := OrganizeFile(s.downloadRoot(), organizeRoot, tpl, organizeRequest{
		SourceRel: rel,
		Stars:     stars,
		Tag:       tag,
		Name:      name,
		TargetDir: strings.TrimSpace(r.PostForm.Get("target_subdir")),
	})
	if err != nil {
		view.Errors = append(view.Errors, err.Error())
		s.renderOrganize(w, r, view, view.Errors)
		return
	}

	s.log.Info("web: file organised",
		zap.String("source", rel), zap.String("dest", res.AbsPath), zap.String("name", res.Name))
	http.Redirect(w, r,
		"/files?path="+url.QueryEscape(view.DirRel)+"&moved="+url.QueryEscape(res.Name),
		http.StatusSeeOther)
}

// handleDeleteFile removes one regular file inside the download root, without
// confirmation. Directories, symlinks and paths outside the root are refused.
func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	rel := strings.Trim(strings.TrimSpace(r.PostForm.Get("path")), "/")
	if rel == "" || rel == "." {
		http.Error(w, "不能删除目录", http.StatusBadRequest)
		return
	}
	src, err := naming.SafeJoin(s.downloadRoot(), rel)
	if err != nil {
		http.Error(w, "路径不合法", http.StatusBadRequest)
		return
	}
	info, err := os.Lstat(src) // #nosec G703 -- src comes from naming.SafeJoin
	if err != nil {
		http.Error(w, "文件不存在或不可访问", http.StatusNotFound)
		return
	}
	if !info.Mode().IsRegular() {
		http.Error(w, "只能删除普通文件", http.StatusBadRequest)
		return
	}
	if err := os.Remove(src); err != nil { // #nosec G703 -- src comes from naming.SafeJoin
		s.log.Error("web: delete file failed", zap.String("path", rel), zap.Error(err))
		http.Error(w, "删除失败："+err.Error(), http.StatusInternalServerError)
		return
	}

	s.log.Info("web: file deleted", zap.String("path", rel))
	if r.Header.Get("X-Requested-With") == "XMLHttpRequest" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		return
	}
	http.Redirect(w, r, "/files?path="+url.QueryEscape(dirOf(rel)), http.StatusSeeOther)
}

// handleOrganizeCheck answers the workspace's collision check: does the exact rendered
// destination name already exist in the selected target directory?
func (s *Server) handleOrganizeCheck(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	sub := strings.Trim(strings.TrimSpace(r.URL.Query().Get("dir")), "/")
	root, _ := s.organizeSettings()
	writeExists := func(exists bool) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Exists bool `json:"exists"`
		}{exists})
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) || strings.ContainsRune(name, 0) {
		writeExists(false)
		return
	}
	if sub != "" {
		var err error
		root, err = naming.SafeJoin(root, sub)
		if err != nil {
			writeExists(false)
			return
		}
	}
	_, err := os.Lstat(filepath.Join(root, filepath.Base(name))) // #nosec G703 -- name is a single base name, no separators
	writeExists(err == nil)
}

// handleAddOrganizeTarget creates a new subdirectory under [organize] path and persists
// its relative path in [organize] targets so it survives container rebuilds.
func (s *Server) handleAddOrganizeTarget(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "cannot parse form", http.StatusBadRequest)
		return
	}
	root, _ := s.organizeSettings()
	dir := strings.TrimSpace(r.PostForm.Get("dir"))
	if dir == "" {
		http.Error(w, "目录不能为空", http.StatusBadRequest)
		return
	}
	if strings.Contains(dir, "..") || strings.ContainsAny(dir, `/\\`) || strings.ContainsRune(dir, 0) || filepath.IsAbs(dir) {
		http.Error(w, "目录名不合法：只能填写当前目录下一级的子目录名", http.StatusBadRequest)
		return
	}
	safeDir, err := naming.SafeJoin(root, dir)
	if err != nil {
		http.Error(w, "目录名不合法", http.StatusBadRequest)
		return
	}

	if err := os.MkdirAll(safeDir, 0o700); err != nil { // #nosec G703 -- safeDir comes from naming.SafeJoin
		s.log.Error("web: creating organise target failed", zap.Error(err))
		http.Error(w, "创建目录失败："+err.Error(), http.StatusInternalServerError)
		return
	}

	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		cfg = config.Default()
	}
	found := false
	for _, existing := range cfg.Organize.Targets {
		if strings.TrimSpace(existing) == dir {
			found = true
			break
		}
	}
	if !found {
		cfg.Organize.Targets = append(cfg.Organize.Targets, dir)
		if err := config.SaveKeepingComments(s.opts.ConfigPath, cfg); err != nil {
			s.log.Error("web: adding organise target failed", zap.Error(err))
			http.Error(w, "保存失败："+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "dir": dir})
}

// handleListOrganizeTargets returns the current list of subdirectories under the organise
// root, so the workspace's select can refresh after adding one.
func (s *Server) handleListOrganizeTargets(w http.ResponseWriter, r *http.Request) {
	root, _ := s.organizeSettings()
	var configured []string
	if cfg, err := config.Load(s.opts.ConfigPath); err == nil {
		configured = cfg.Organize.Targets
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"targets": organizeSubdirs(root, configured)})
}

// renderOrganize renders the organize form with the server's current settings filled in.
func (s *Server) renderOrganize(w http.ResponseWriter, r *http.Request, view organizeView, errs []string) {
	root, tpl := s.organizeSettings()
	view.Title = "整理"
	view.DestRoot = root
	view.Template = tpl
	view.Errors = errs
	if view.Stars < MinStars || view.Stars > MaxStars {
		view.Stars = 4
	}
	s.render(w, http.StatusOK, "organize.html", view)
}

// organizeSettings returns the organize root and template currently configured.
func (s *Server) organizeSettings() (root, tpl string) {
	root = strings.TrimSpace(s.opts.OrganizeRoot)
	tpl = ""

	if cfg, err := config.Load(s.opts.ConfigPath); err == nil {
		if root == "" {
			root = strings.TrimSpace(cfg.Organize.Path)
		}
		tpl = strings.TrimSpace(cfg.Organize.Template)
	}
	if root == "" {
		root = DefaultOrganizePath
	}
	if tpl == "" {
		tpl = DefaultOrganizeTemplate
	}
	return root, tpl
}
