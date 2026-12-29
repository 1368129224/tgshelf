package web

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/1368129224/tgshelf/internal/bot"
	internfs "github.com/1368129224/tgshelf/internal/fs"
	"github.com/1368129224/tgshelf/internal/state"
)

type tagStat struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type kindStat struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type dirStats struct {
	Exists     bool       `json:"exists"`
	Root       string     `json:"root"`
	TotalFiles int        `json:"total_files"`
	TotalDirs  int        `json:"total_dirs"`
	TotalBytes int64      `json:"total_bytes"`
	PartsFiles int        `json:"parts_files"`
	PartsBytes int64      `json:"parts_bytes"`
	ByTag      []tagStat  `json:"by_tag"`
	ByKind     []kindStat `json:"by_kind"`
	ScannedAt  time.Time  `json:"scanned_at"`
}

type diskStats struct {
	Available   bool    `json:"available"`
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Avail       uint64  `json:"avail"`
	UsedPercent float64 `json:"used_percent"`
}

type taskSummary struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Done      int `json:"done"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
}

type configSummary struct {
	ConfigPath        string   `json:"config_path"`
	DownloadPath      string   `json:"download_path"`
	Tags              []string `json:"tags"`
	MaxConcurrency    int      `json:"max_concurrency"`
	Threads           int      `json:"threads"`
	FileConcurrency   int      `json:"file_concurrency"`
	SkipSame          bool     `json:"skip_same"`
	RewriteExt        bool     `json:"rewrite_ext"`
	Takeout           bool     `json:"takeout"`
	KeepParts         bool     `json:"keep_parts"`
	Debug             bool     `json:"debug"`
	Proxy             string   `json:"proxy"`
	Identity          string   `json:"identity"`
	Template          string   `json:"template"`
	Include           []string `json:"include"`
	Exclude           []string `json:"exclude"`
	Kinds             []string `json:"kinds"`
	MinSize           int64    `json:"min_size"`
	MaxSize           int64    `json:"max_size"`
	AllowedUsersCount int      `json:"allowed_users_count"`
	AdminUsersCount   int      `json:"admin_users_count"`
}

type overviewResponse struct {
	OK         bool                `json:"ok"`
	Mode       string              `json:"mode"`
	UptimeSec  int64               `json:"uptime_sec"`
	StartedAt  time.Time           `json:"started_at"`
	GoVersion  string              `json:"go_version"`
	Goroutines int                 `json:"goroutines"`
	Auth       bool                `json:"auth_enabled"`
	CanReload  bool                `json:"can_reload"`
	CanRestart bool                `json:"can_restart"`
	SessionOK  bool                `json:"session_exists"`
	Entities   int                 `json:"entities_count"`
	Account    bot.AccountSnapshot `json:"account"`
	Tasks      taskSummary         `json:"tasks"`
	Recent     []taskView          `json:"recent_tasks"`
	Disk       diskStats           `json:"disk"`
	Storage    dirStats            `json:"storage"`
	Config     configSummary       `json:"config"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	forceRefresh := r.URL.Query().Get("refresh") == "1"

	tasks, entities, err := s.readTasksAndEntities()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取任务状态失败: "+err.Error())
		return
	}

	var live map[string]bot.LiveProgress
	account := bot.AccountSnapshot{LoggedIn: false, Status: "独立面板模式（未挂载 Bot）"}
	if ctrl := s.controller(); ctrl != nil {
		live = ctrl.LiveProgressSnapshot()
		account = ctrl.AccountInfo(r.Context())
	} else if s.sessionExists() {
		account.Status = "已发现 session 文件（独立面板模式）"
	}

	summary := summarizeTasks(tasks)
	views := buildTaskViews(tasks, live)
	recentLimit := 8
	if len(views) > recentLimit {
		views = views[:recentLimit]
	}

	storage := s.getDirStats(forceRefresh)
	disk := s.getDiskStats()

	mode := "bot+web"
	if s.opts.WebOnly {
		mode = "web-only"
	}

	writeJSON(w, http.StatusOK, overviewResponse{
		OK:         true,
		Mode:       mode,
		UptimeSec:  int64(time.Since(s.startedAt).Seconds()),
		StartedAt:  s.startedAt,
		GoVersion:  runtime.Version(),
		Goroutines: runtime.NumGoroutine(),
		Auth:       s.auth.enabled(),
		CanReload:  s.opts.ReloadFunc != nil,
		CanRestart: s.opts.RestartFunc != nil,
		SessionOK:  s.sessionExists(),
		Entities:   len(entities),
		Account:    account,
		Tasks:      summary,
		Recent:     views,
		Disk:       disk,
		Storage:    storage,
		Config:     s.buildConfigSummary(),
	})
}

func summarizeTasks(tasks []state.Task) taskSummary {
	var out taskSummary
	out.Total = len(tasks)
	for _, t := range tasks {
		switch t.State {
		case state.StateRunning:
			out.Running++
		case state.StatePending:
			out.Pending++
		case state.StateDone:
			out.Done++
		case state.StateFailed:
			out.Failed++
		case state.StateCancelled:
			out.Cancelled++
		}
	}
	return out
}

func (s *Server) buildConfigSummary() configSummary {
	cs := configSummary{
		ConfigPath:   s.opts.ConfigPath,
		DownloadPath: s.downloadRoot(),
		Proxy:        "未配置",
	}
	cfg := s.currentConfig()
	if cfg == nil {
		return cs
	}
	cs.Tags = append([]string(nil), cfg.Tags...)
	cs.MaxConcurrency = cfg.Bot.MaxConcurrency
	cs.Threads = cfg.Download.Threads
	cs.FileConcurrency = cfg.Download.FileConcurrency
	cs.SkipSame = cfg.Download.SkipSame
	cs.RewriteExt = cfg.Download.RewriteExt
	cs.Takeout = cfg.Download.Takeout
	cs.KeepParts = cfg.Download.KeepParts
	cs.Debug = cfg.Debug
	cs.Proxy = maskProxyURL(cfg.ProxyURL)
	cs.Identity = cfg.Telegram.EffectiveIdentity()
	cs.Template = cfg.Download.Template
	cs.Include = append([]string(nil), cfg.Download.Include...)
	cs.Exclude = append([]string(nil), cfg.Download.Exclude...)
	cs.Kinds = append([]string(nil), cfg.Download.Kinds...)
	cs.MinSize = cfg.Download.MinSize
	cs.MaxSize = cfg.Download.MaxSize
	cs.AllowedUsersCount = len(cfg.Bot.AllowedUserIDs)
	cs.AdminUsersCount = len(cfg.Bot.AdminUserIDs)
	return cs
}

func (s *Server) getDiskStats() diskStats {
	root := s.downloadRoot()
	if root == "" {
		return diskStats{}
	}
	target := root
	if _, err := os.Stat(target); err != nil {
		parent := filepath.Dir(target)
		if _, perr := os.Stat(parent); perr == nil {
			target = parent
		} else {
			return diskStats{}
		}
	}
	info, err := internfs.DiskUsage(target)
	if err != nil || info.Total == 0 {
		return diskStats{}
	}
	return diskStats{
		Available:   true,
		Total:       info.Total,
		Used:        info.Used,
		Avail:       info.Avail,
		UsedPercent: float64(info.Used) / float64(info.Total) * 100,
	}
}

func (s *Server) invalidateDirStats() {
	s.statsMu.Lock()
	s.statsCache = nil
	s.statsAt = time.Time{}
	s.statsMu.Unlock()
}

func (s *Server) getDirStats(force bool) dirStats {
	s.statsMu.Lock()
	if !force && s.statsCache != nil && time.Since(s.statsAt) < s.statsTTL {
		cp := *s.statsCache
		s.statsMu.Unlock()
		return cp
	}
	s.statsMu.Unlock()

	computed := scanDownloadDir(s.downloadRoot())

	s.statsMu.Lock()
	s.statsCache = &computed
	s.statsAt = time.Now()
	s.statsMu.Unlock()
	return computed
}

func scanDownloadDir(root string) dirStats {
	out := dirStats{
		Root:      root,
		ScannedAt: time.Now(),
	}
	if root == "" {
		return out
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return out
	}
	out.Exists = true

	tagMap := make(map[string]*tagStat)
	kindMap := map[string]*kindStat{
		"video":   {Kind: "video", Label: "视频"},
		"audio":   {Kind: "audio", Label: "音频"},
		"image":   {Kind: "image", Label: "图片"},
		"doc":     {Kind: "doc", Label: "文档"},
		"archive": {Kind: "archive", Label: "压缩包"},
		"other":   {Kind: "other", Label: "其他"},
	}

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == root {
			return nil
		}
		// Never follow symlinks out of the download root.
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		parts := strings.Split(relSlash, "/")

		// Track .parts staging directory separately so incomplete chunks don't skew finished stats.
		if parts[0] == ".parts" {
			if !d.IsDir() {
				if fi, err := d.Info(); err == nil {
					out.PartsFiles++
					out.PartsBytes += fi.Size()
				}
			}
			return nil
		}

		if d.IsDir() {
			out.TotalDirs++
			return nil
		}

		fi, err := d.Info()
		if err != nil {
			return nil
		}
		sz := fi.Size()
		out.TotalFiles++
		out.TotalBytes += sz

		// Top-level directory acts as the tag bucket; root-level files go to "(根目录)".
		tagName := "(根目录)"
		if len(parts) > 1 {
			tagName = parts[0]
		}
		ts, ok := tagMap[tagName]
		if !ok {
			ts = &tagStat{Name: tagName}
			tagMap[tagName] = ts
		}
		ts.Files++
		ts.Bytes += sz

		k := classifyFileKind(d.Name())
		ks := kindMap[k]
		ks.Files++
		ks.Bytes += sz
		return nil
	})

	out.ByTag = make([]tagStat, 0, len(tagMap))
	for _, ts := range tagMap {
		out.ByTag = append(out.ByTag, *ts)
	}
	sort.Slice(out.ByTag, func(i, j int) bool {
		if out.ByTag[i].Bytes != out.ByTag[j].Bytes {
			return out.ByTag[i].Bytes > out.ByTag[j].Bytes
		}
		return out.ByTag[i].Name < out.ByTag[j].Name
	})

	kindOrder := []string{"video", "audio", "image", "doc", "archive", "other"}
	out.ByKind = make([]kindStat, 0, len(kindOrder))
	for _, k := range kindOrder {
		if ks := kindMap[k]; ks.Files > 0 {
			out.ByKind = append(out.ByKind, *ks)
		}
	}
	return out
}
