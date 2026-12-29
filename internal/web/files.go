package web

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/1368129224/tgshelf/internal/naming"
)

type breadcrumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type fileEntry struct {
	Name        string    `json:"name"`
	Path        string    `json:"path"`
	IsDir       bool      `json:"is_dir"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"mod_time"`
	Kind        string    `json:"kind"`
	Previewable bool      `json:"previewable"`
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	root := s.downloadRoot()
	if root == "" {
		writeError(w, http.StatusInternalServerError, "未配置下载目录")
		return
	}
	rel := cleanRelParam(r.URL.Query().Get("path"))
	target, err := naming.SafeJoin(root, rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法路径")
		return
	}

	info, err := os.Stat(target) // #nosec G703 -- target is confined to downloadRoot via naming.SafeJoin
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && rel == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":          true,
				"exists":      false,
				"path":        "",
				"root":        root,
				"breadcrumbs": buildBreadcrumbs(""),
				"entries":     []fileEntry{},
				"total_files": 0,
				"total_dirs":  0,
				"total_bytes": 0,
			})
			return
		}
		writeError(w, http.StatusNotFound, "目录不存在")
		return
	}
	if !info.IsDir() {
		writeError(w, http.StatusBadRequest, "目标不是目录")
		return
	}

	dirEntries, err := os.ReadDir(target) // #nosec G703 -- target is confined to downloadRoot via naming.SafeJoin
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取目录失败: "+err.Error())
		return
	}

	entries := make([]fileEntry, 0, len(dirEntries))
	var totalFiles, totalDirs int
	var totalBytes int64

	for _, de := range dirEntries {
		name := de.Name()
		// Skip symlinks so users cannot traverse outside the download root.
		if de.Type()&os.ModeSymlink != 0 {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		entryPath := name
		if rel != "" {
			entryPath = rel + "/" + name
		}
		isDir := de.IsDir()
		kind := "dir"
		preview := false
		size := int64(0)
		if isDir {
			totalDirs++
		} else {
			size = fi.Size()
			totalFiles++
			totalBytes += size
			kind = classifyFileKind(name)
			preview = isPreviewable(name)
		}
		entries = append(entries, fileEntry{
			Name:        name,
			Path:        entryPath,
			IsDir:       isDir,
			Size:        size,
			ModTime:     fi.ModTime(),
			Kind:        kind,
			Previewable: preview,
		})
	}

	sortBy := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort")))
	order := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("order")))
	desc := order == "desc"
	sortFileEntries(entries, sortBy, desc)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"exists":      true,
		"path":        rel,
		"root":        root,
		"breadcrumbs": buildBreadcrumbs(rel),
		"entries":     entries,
		"total_files": totalFiles,
		"total_dirs":  totalDirs,
		"total_bytes": totalBytes,
	})
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	s.serveFile(w, r, true)
}

func (s *Server) handleRawFile(w http.ResponseWriter, r *http.Request) {
	s.serveFile(w, r, false)
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, attachment bool) {
	root := s.downloadRoot()
	rel := cleanRelParam(r.URL.Query().Get("path"))
	if root == "" || rel == "" {
		writeError(w, http.StatusBadRequest, "缺少文件路径")
		return
	}
	target, err := naming.SafeJoin(root, rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法路径")
		return
	}
	linfo, err := os.Lstat(target) // #nosec G703 -- target is confined to downloadRoot via naming.SafeJoin
	if err != nil {
		writeError(w, http.StatusNotFound, "文件不存在")
		return
	}
	if !linfo.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "仅支持普通文件")
		return
	}
	f, err := os.Open(target) // #nosec G304,G703 -- target is validated via naming.SafeJoin and Lstat(IsRegular)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法打开文件")
		return
	}
	defer func() { _ = f.Close() }()

	name := filepath.Base(target)
	if ct := mediaMIME(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	disp := "inline"
	if attachment {
		disp = "attachment"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("%s; filename*=UTF-8''%s", disp, url.PathEscape(name)))
	http.ServeContent(w, r, name, linfo.ModTime(), f)
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	root := s.downloadRoot()
	rel := cleanRelParam(r.URL.Query().Get("path"))
	if root == "" || rel == "" {
		writeError(w, http.StatusBadRequest, "缺少文件路径")
		return
	}
	target, err := naming.SafeJoin(root, rel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "非法路径")
		return
	}
	linfo, err := os.Lstat(target) // #nosec G703 -- target is confined to downloadRoot via naming.SafeJoin
	if err != nil {
		writeError(w, http.StatusNotFound, "文件不存在")
		return
	}
	if !linfo.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "仅允许删除普通文件")
		return
	}
	if err := os.Remove(target); err != nil { // #nosec G703 -- target is validated via naming.SafeJoin and Lstat(IsRegular)
		writeError(w, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}
	s.invalidateDirStats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"path": rel,
	})
}

func cleanRelParam(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." {
		return ""
	}
	return s
}

func buildBreadcrumbs(rel string) []breadcrumb {
	crumbs := []breadcrumb{{Name: "下载根目录", Path: ""}}
	if rel == "" {
		return crumbs
	}
	parts := strings.Split(strings.Trim(filepath.ToSlash(rel), "/"), "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		crumbs = append(crumbs, breadcrumb{Name: p, Path: cur})
	}
	return crumbs
}

func sortFileEntries(entries []fileEntry, by string, desc bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		var less bool
		switch by {
		case "size":
			if entries[i].Size != entries[j].Size {
				less = entries[i].Size < entries[j].Size
			} else {
				less = strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
			}
		case "mtime":
			if !entries[i].ModTime.Equal(entries[j].ModTime) {
				less = entries[i].ModTime.Before(entries[j].ModTime)
			} else {
				less = strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
			}
		default:
			less = strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		}
		if desc {
			return !less
		}
		return less
	})
}

func classifyFileKind(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v", ".webm", ".mov", ".mkv", ".avi", ".ts", ".flv", ".wmv":
		return "video"
	case ".mp3", ".m4a", ".aac", ".ogg", ".oga", ".opus", ".flac", ".wav", ".wma":
		return "audio"
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg", ".avif", ".heic":
		return "image"
	case ".pdf", ".txt", ".md", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".csv", ".json", ".epub":
		return "doc"
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz", ".tgz":
		return "archive"
	default:
		return "other"
	}
}

func isPreviewable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v", ".webm", ".mov", ".mkv",
		".mp3", ".m4a", ".aac", ".ogg", ".oga", ".opus", ".flac", ".wav",
		".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".svg":
		return true
	default:
		return false
	}
}

func mediaMIME(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".aac":
		return "audio/mp4"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	case ".flac":
		return "audio/flac"
	case ".wav":
		return "audio/wav"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return mime.TypeByExtension(ext)
	}
}
