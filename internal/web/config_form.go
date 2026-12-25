package web

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/1368129224/tgshelf/internal/config"
)

// applyConfigForm copies the submitted form values onto base and returns the resulting
// config plus the parse errors found on the way.
//
// base carries the values of fields the form does not expose (and the current file's
// content for anything the user left untouched), so a partial form never resets a field
// it does not know about.
func applyConfigForm(base *config.Config, form url.Values) (*config.Config, []string) {
	cfg := *base // value copy: nested structs and slices are copied below as needed
	var errs []string

	get := func(name string) string { return strings.TrimSpace(form.Get(name)) }

	// --- top level ---
	cfg.Debug = form.Get("debug") != ""
	cfg.BotToken = get("bot_token")
	cfg.DownloadPath = get("download_path")
	cfg.ProxyURL = get("proxy_url")
	cfg.Tags = splitList(form.Get("tags"))

	// --- [telegram] ---
	cfg.Telegram.Identity = get("telegram.identity")
	cfg.Telegram.APIID = parseInt(&errs, "telegram.api_id", get("telegram.api_id"))
	cfg.Telegram.APIHash = get("telegram.api_hash")
	cfg.Telegram.Session = get("telegram.session")
	cfg.Telegram.DeviceModel = get("telegram.device_model")
	cfg.Telegram.SystemVersion = get("telegram.system_version")
	cfg.Telegram.AppVersion = get("telegram.app_version")
	cfg.Telegram.LangPack = get("telegram.lang_pack")

	// --- [bot] ---
	cfg.Bot.MaxConcurrency = parseInt(&errs, "bot.max_concurrency", get("bot.max_concurrency"))
	cfg.Bot.AllowedUserIDs = parseInt64List(&errs, "bot.allowed_user_ids", form.Get("bot.allowed_user_ids"))
	cfg.Bot.AdminUserIDs = parseInt64List(&errs, "bot.admin_user_ids", form.Get("bot.admin_user_ids"))

	// --- [organize] ---
	// form.Has, not form.Get: a submission from a page that does not carry these fields
	// must keep the current values instead of wiping them.
	if form.Has("organize.path") {
		cfg.Organize.Path = get("organize.path")
	}
	if form.Has("organize.targets") {
		cfg.Organize.Targets = splitList(form.Get("organize.targets"))
	}
	if form.Has("organize.template") {
		cfg.Organize.Template = get("organize.template")
	}

	// --- [download] ---
	cfg.Download.Threads = parseInt(&errs, "download.threads", get("download.threads"))
	cfg.Download.FileConcurrency = parseInt(&errs, "download.file_concurrency", get("download.file_concurrency"))
	cfg.Download.SkipSame = form.Get("download.skip_same") != ""
	cfg.Download.RewriteExt = form.Get("download.rewrite_ext") != ""
	cfg.Download.Desc = form.Get("download.desc") != ""
	cfg.Download.Takeout = form.Get("download.takeout") != ""
	cfg.Download.Include = splitList(form.Get("download.include"))
	cfg.Download.Exclude = splitList(form.Get("download.exclude"))
	cfg.Download.Template = get("download.template")
	cfg.Download.KeepParts = form.Get("download.keep_parts") != ""
	cfg.Download.CacheDialogsHours = parseInt(&errs, "download.cache_dialogs_hours", get("download.cache_dialogs_hours"))
	cfg.Download.MinSize = parseInt64(&errs, "download.min_size", get("download.min_size"))
	cfg.Download.MaxSize = parseInt64(&errs, "download.max_size", get("download.max_size"))
	cfg.Download.Kinds = splitList(form.Get("download.kinds"))

	return &cfg, errs
}

// splitList parses a textarea of list values. Both one-per-line and comma-separated
// input are accepted, blank entries are dropped and the result is never nil (so the
// TOML writer emits "[]" instead of omitting the key).
func splitList(raw string) []string {
	out := []string{}
	for _, line := range strings.Split(raw, "\n") {
		for _, part := range strings.Split(line, ",") {
			if v := strings.TrimSpace(part); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

// parseInt parses an integer form field, recording a readable error instead of failing
// the whole submission. An empty field is 0, which Validate then judges on its own terms.
func parseInt(errs *[]string, field, raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("%s: 不是合法整数（%q）", field, raw))
		return 0
	}
	return n
}

// parseInt64 is parseInt for 64-bit fields (min_size / max_size).
func parseInt64(errs *[]string, field, raw string) int64 {
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("%s: 不是合法整数（%q）", field, raw))
		return 0
	}
	return n
}

// parseInt64List parses a list of Telegram user IDs.
func parseInt64List(errs *[]string, field, raw string) []int64 {
	out := []int64{}
	for _, item := range splitList(raw) {
		n, err := strconv.ParseInt(item, 10, 64)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("%s: 不是合法用户 ID（%q）", field, item))
			continue
		}
		out = append(out, n)
	}
	return out
}
