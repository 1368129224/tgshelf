package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/1368129224/tgshelf/internal/config"
)

type configPayload struct {
	AutoReload   bool     `json:"auto_reload,omitempty"`
	Force        bool     `json:"force,omitempty"`
	Debug        bool     `json:"debug"`
	BotToken     string   `json:"bot_token,omitempty"`
	DownloadPath string   `json:"download_path"`
	Tags         []string `json:"tags"`
	ProxyURL     string   `json:"proxy_url"`

	Telegram struct {
		Identity      string `json:"identity"`
		APIID         int    `json:"api_id"`
		APIHash       string `json:"api_hash,omitempty"`
		ClearAPIHash  bool   `json:"clear_api_hash,omitempty"`
		Session       string `json:"session"`
		DeviceModel   string `json:"device_model"`
		SystemVersion string `json:"system_version"`
		AppVersion    string `json:"app_version"`
		LangPack      string `json:"lang_pack"`
	} `json:"telegram"`

	Bot struct {
		MaxConcurrency int     `json:"max_concurrency"`
		AllowedUserIDs []int64 `json:"allowed_user_ids"`
		AdminUserIDs   []int64 `json:"admin_user_ids"`
	} `json:"bot"`

	Download struct {
		Threads           int      `json:"threads"`
		FileConcurrency   int      `json:"file_concurrency"`
		SkipSame          bool     `json:"skip_same"`
		RewriteExt        bool     `json:"rewrite_ext"`
		Desc              bool     `json:"desc"`
		Takeout           bool     `json:"takeout"`
		Include           []string `json:"include"`
		Exclude           []string `json:"exclude"`
		MinSize           int64    `json:"min_size"`
		MaxSize           int64    `json:"max_size"`
		Kinds             []string `json:"kinds"`
		Template          string   `json:"template"`
		KeepParts         bool     `json:"keep_parts"`
		CacheDialogsHours int      `json:"cache_dialogs_hours"`
	} `json:"download"`
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	cfg, fromFile := s.loadEditableConfig()
	payload := configToPayload(cfg)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"config_path":      s.opts.ConfigPath,
		"writable":         s.opts.ConfigPath != "",
		"can_reload":       s.opts.ReloadFunc != nil,
		"can_restart":      s.opts.RestartFunc != nil,
		"from_file":        fromFile,
		"bot_token_set":    strings.TrimSpace(cfg.BotToken) != "",
		"bot_token_masked": maskSecret(cfg.BotToken),
		"api_hash_set":     strings.TrimSpace(cfg.Telegram.APIHash) != "",
		"api_hash_masked":  maskSecret(cfg.Telegram.APIHash),
		"env_overrides":    detectEnvOverrides(),
		"config":           payload,
	})
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.ConfigPath == "" {
		writeError(w, http.StatusConflict, "未指定配置文件路径，无法保存配置")
		return
	}

	var req configPayload
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "配置 JSON 格式无效: "+err.Error())
		return
	}

	existing, _ := s.loadEditableConfig()
	next := payloadToConfig(req, existing)

	if err := next.Validate(); err != nil {
		var verr *config.ValidationError
		if errors.As(err, &verr) {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"ok":     false,
				"error":  err.Error(),
				"errors": verr.Errors,
			})
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := config.SaveKeepingComments(s.opts.ConfigPath, next); err != nil {
		writeError(w, http.StatusInternalServerError, "写入配置文件失败: "+err.Error())
		return
	}

	s.SetCurrentConfig(next)

	reloaded := false
	activeTasks := 0
	msg := "配置已保存（保留原有注释）"
	if req.AutoReload && s.opts.ReloadFunc != nil {
		if active := s.activeTaskCount(); active > 0 && !req.Force {
			activeTasks = active
			msg = fmt.Sprintf("配置已保存；当前有 %d 个活跃下载任务未自动热重载，可稍后点击「热重载生效」或「重启服务」", active)
		} else if rerr := s.opts.ReloadFunc(r.Context()); rerr != nil {
			msg = "配置已保存，但热重载失败（请检查配置或尝试重启服务）: " + rerr.Error()
		} else {
			reloaded = true
			msg = "配置已保存并热重载生效"
		}
	} else if s.opts.ReloadFunc != nil {
		msg = "配置已保存（保留原有注释）；点击「热重载生效」或「重启服务」即可应用"
	} else {
		msg = "配置已保存（保留原有注释）；重启服务后全部运行参数生效"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"reloaded":         reloaded,
		"active_tasks":     activeTasks,
		"can_reload":       s.opts.ReloadFunc != nil,
		"can_restart":      s.opts.RestartFunc != nil,
		"message":          msg,
		"bot_token_set":    strings.TrimSpace(next.BotToken) != "",
		"bot_token_masked": maskSecret(next.BotToken),
		"api_hash_set":     strings.TrimSpace(next.Telegram.APIHash) != "",
		"api_hash_masked":  maskSecret(next.Telegram.APIHash),
		"config":           configToPayload(next),
	})
}

func (s *Server) loadEditableConfig() (*config.Config, bool) {
	if s.opts.ConfigPath != "" {
		if diskCfg, err := config.LoadFile(s.opts.ConfigPath); err == nil {
			return diskCfg, true
		}
	}
	if cur := s.currentConfig(); cur != nil {
		cp := *cur
		return &cp, false
	}
	return config.Default(), false
}

func configToPayload(cfg *config.Config) configPayload {
	var p configPayload
	p.Debug = cfg.Debug
	p.DownloadPath = cfg.DownloadPath
	p.Tags = nonNilStrings(cfg.Tags)
	p.ProxyURL = cfg.ProxyURL

	p.Telegram.Identity = cfg.Telegram.EffectiveIdentity()
	p.Telegram.APIID = cfg.Telegram.APIID
	p.Telegram.Session = cfg.Telegram.Session
	p.Telegram.DeviceModel = cfg.Telegram.DeviceModel
	p.Telegram.SystemVersion = cfg.Telegram.SystemVersion
	p.Telegram.AppVersion = cfg.Telegram.AppVersion
	p.Telegram.LangPack = cfg.Telegram.LangPack

	p.Bot.MaxConcurrency = cfg.Bot.MaxConcurrency
	p.Bot.AllowedUserIDs = nonNilInt64s(cfg.Bot.AllowedUserIDs)
	p.Bot.AdminUserIDs = nonNilInt64s(cfg.Bot.AdminUserIDs)

	p.Download.Threads = cfg.Download.Threads
	p.Download.FileConcurrency = cfg.Download.FileConcurrency
	p.Download.SkipSame = cfg.Download.SkipSame
	p.Download.RewriteExt = cfg.Download.RewriteExt
	p.Download.Desc = cfg.Download.Desc
	p.Download.Takeout = cfg.Download.Takeout
	p.Download.Include = nonNilStrings(cfg.Download.Include)
	p.Download.Exclude = nonNilStrings(cfg.Download.Exclude)
	p.Download.MinSize = cfg.Download.MinSize
	p.Download.MaxSize = cfg.Download.MaxSize
	p.Download.Kinds = nonNilStrings(cfg.Download.Kinds)
	p.Download.Template = cfg.Download.Template
	p.Download.KeepParts = cfg.Download.KeepParts
	p.Download.CacheDialogsHours = cfg.Download.CacheDialogsHours
	return p
}

func payloadToConfig(p configPayload, prev *config.Config) *config.Config {
	cfg := config.Default()
	cfg.Debug = p.Debug
	cfg.BotToken = strings.TrimSpace(p.BotToken)
	if cfg.BotToken == "" && prev != nil {
		cfg.BotToken = prev.BotToken
	}
	cfg.DownloadPath = strings.TrimSpace(p.DownloadPath)
	cfg.Tags = cleanStringList(p.Tags)
	cfg.ProxyURL = strings.TrimSpace(p.ProxyURL)

	cfg.Telegram.Identity = strings.TrimSpace(p.Telegram.Identity)
	cfg.Telegram.APIID = p.Telegram.APIID
	if p.Telegram.ClearAPIHash || p.Telegram.APIID == 0 {
		cfg.Telegram.APIHash = ""
	} else if v := strings.TrimSpace(p.Telegram.APIHash); v != "" {
		cfg.Telegram.APIHash = v
	} else if prev != nil {
		cfg.Telegram.APIHash = prev.Telegram.APIHash
	}
	cfg.Telegram.Session = strings.TrimSpace(p.Telegram.Session)
	cfg.Telegram.DeviceModel = strings.TrimSpace(p.Telegram.DeviceModel)
	cfg.Telegram.SystemVersion = strings.TrimSpace(p.Telegram.SystemVersion)
	cfg.Telegram.AppVersion = strings.TrimSpace(p.Telegram.AppVersion)
	cfg.Telegram.LangPack = strings.TrimSpace(p.Telegram.LangPack)

	cfg.Bot.MaxConcurrency = p.Bot.MaxConcurrency
	cfg.Bot.AllowedUserIDs = nonNilInt64s(p.Bot.AllowedUserIDs)
	cfg.Bot.AdminUserIDs = nonNilInt64s(p.Bot.AdminUserIDs)

	cfg.Download.Threads = p.Download.Threads
	cfg.Download.FileConcurrency = p.Download.FileConcurrency
	cfg.Download.SkipSame = p.Download.SkipSame
	cfg.Download.RewriteExt = p.Download.RewriteExt
	cfg.Download.Desc = p.Download.Desc
	cfg.Download.Takeout = p.Download.Takeout
	cfg.Download.Include = cleanStringList(p.Download.Include)
	cfg.Download.Exclude = cleanStringList(p.Download.Exclude)
	cfg.Download.MinSize = p.Download.MinSize
	cfg.Download.MaxSize = p.Download.MaxSize
	cfg.Download.Kinds = cleanStringList(p.Download.Kinds)
	cfg.Download.Template = strings.TrimSpace(p.Download.Template)
	cfg.Download.KeepParts = p.Download.KeepParts
	cfg.Download.CacheDialogsHours = p.Download.CacheDialogsHours
	return cfg
}

func cleanStringList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return cp
}

func nonNilInt64s(in []int64) []int64 {
	if len(in) == 0 {
		return []int64{}
	}
	cp := make([]int64, len(in))
	copy(cp, in)
	return cp
}

func maskSecret(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) <= 8 {
		return "****"
	}
	return s[:4] + "••••" + s[len(s)-4:]
}

func detectEnvOverrides() []string {
	var out []string
	for _, name := range []string{"TGSHELF_BOT_TOKEN", "TDFB_BOT_TOKEN", "TG_API_ID", "TG_API_HASH"} {
		if os.Getenv(name) != "" {
			out = append(out, name)
		}
	}
	return out
}
