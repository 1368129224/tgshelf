package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"

	internfs "github.com/1368129224/tgshelf/internal/fs"
	"github.com/pelletier/go-toml/v2"
)

// Default returns a fresh Config populated with built-in defaults.
func Default() *Config {
	return defaults()
}

// LoadFile loads the TOML configuration file at path without applying environment
// variable overrides. Used by configuration editors so env overrides are not baked
// unintentionally into the file.
func LoadFile(path string) (*Config, error) {
	cfg := defaults()
	data, err := os.ReadFile(path) // #nosec G304 -- config path comes from CLI flag or TGSHELF_CONFIG env var
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotExist, path)
		}
		return nil, fmt.Errorf("reading config file %q: %w", path, err)
	}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing config file %q: %w", path, err)
	}
	return cfg, nil
}

type fieldUpdate struct {
	section string
	key     string
	val     string
}

// SaveKeepingComments updates path with the values from cfg while keeping existing
// comments, section order, unknown keys/sections, and unchanged lines untouched.
// When path does not exist yet it starts from defaultConfigTemplate.
func SaveKeepingComments(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("config: nil Config")
	}

	rawBytes, err := os.ReadFile(path) // #nosec G304 -- config path comes from CLI flag or TGSHELF_CONFIG env var
	var baseText string
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading config file %q: %w", path, err)
		}
		baseText = defaultConfigTemplate
	} else {
		baseText = string(rawBytes)
	}

	prev := defaults()
	if err := toml.Unmarshal([]byte(baseText), prev); err != nil {
		// If the existing file cannot be parsed, fall back to the commented template
		// so the user can recover from a broken file through the UI.
		baseText = defaultConfigTemplate
		prev = defaults()
	}

	updates := diffConfigFields(prev, cfg)
	if len(updates) == 0 && err == nil {
		// File already exists and nothing changed: do not churn the file on disk.
		return nil
	}

	out := applyTOMLUpdates(baseText, updates)
	if err := internfs.AtomicWriteFile(path, []byte(out), 0o600); err != nil {
		return fmt.Errorf("writing config to %q: %w", path, err)
	}
	return nil
}

func diffConfigFields(prev, next *Config) []fieldUpdate {
	var out []fieldUpdate
	add := func(section, key string, changed bool, formatted string) {
		if changed {
			out = append(out, fieldUpdate{section: section, key: key, val: formatted})
		}
	}

	// Root section
	add("", "debug", prev.Debug != next.Debug, fmtBool(next.Debug))
	add("", "bot_token", prev.BotToken != next.BotToken, fmtString(next.BotToken))
	add("", "download_path", prev.DownloadPath != next.DownloadPath, fmtString(next.DownloadPath))
	add("", "tags", !equalStringSlice(prev.Tags, next.Tags), fmtStringSlice(next.Tags))
	add("", "proxy_url", prev.ProxyURL != next.ProxyURL, fmtString(next.ProxyURL))

	// [telegram]
	add("telegram", "identity", prev.Telegram.Identity != next.Telegram.Identity, fmtString(next.Telegram.Identity))
	add("telegram", "api_id", prev.Telegram.APIID != next.Telegram.APIID, strconv.Itoa(next.Telegram.APIID))
	add("telegram", "api_hash", prev.Telegram.APIHash != next.Telegram.APIHash, fmtString(next.Telegram.APIHash))
	add("telegram", "session", prev.Telegram.Session != next.Telegram.Session, fmtString(next.Telegram.Session))
	add("telegram", "device_model", prev.Telegram.DeviceModel != next.Telegram.DeviceModel, fmtString(next.Telegram.DeviceModel))
	add("telegram", "system_version", prev.Telegram.SystemVersion != next.Telegram.SystemVersion, fmtString(next.Telegram.SystemVersion))
	add("telegram", "app_version", prev.Telegram.AppVersion != next.Telegram.AppVersion, fmtString(next.Telegram.AppVersion))
	add("telegram", "lang_pack", prev.Telegram.LangPack != next.Telegram.LangPack, fmtString(next.Telegram.LangPack))

	// [bot]
	add("bot", "max_concurrency", prev.Bot.MaxConcurrency != next.Bot.MaxConcurrency, strconv.Itoa(next.Bot.MaxConcurrency))
	add("bot", "allowed_user_ids", !equalInt64Slice(prev.Bot.AllowedUserIDs, next.Bot.AllowedUserIDs), fmtInt64Slice(next.Bot.AllowedUserIDs))
	add("bot", "admin_user_ids", !equalInt64Slice(prev.Bot.AdminUserIDs, next.Bot.AdminUserIDs), fmtInt64Slice(next.Bot.AdminUserIDs))

	// [download]
	add("download", "threads", prev.Download.Threads != next.Download.Threads, strconv.Itoa(next.Download.Threads))
	add("download", "file_concurrency", prev.Download.FileConcurrency != next.Download.FileConcurrency, strconv.Itoa(next.Download.FileConcurrency))
	add("download", "skip_same", prev.Download.SkipSame != next.Download.SkipSame, fmtBool(next.Download.SkipSame))
	add("download", "rewrite_ext", prev.Download.RewriteExt != next.Download.RewriteExt, fmtBool(next.Download.RewriteExt))
	add("download", "desc", prev.Download.Desc != next.Download.Desc, fmtBool(next.Download.Desc))
	add("download", "takeout", prev.Download.Takeout != next.Download.Takeout, fmtBool(next.Download.Takeout))
	add("download", "include", !equalStringSlice(prev.Download.Include, next.Download.Include), fmtStringSlice(next.Download.Include))
	add("download", "exclude", !equalStringSlice(prev.Download.Exclude, next.Download.Exclude), fmtStringSlice(next.Download.Exclude))
	add("download", "min_size", prev.Download.MinSize != next.Download.MinSize, strconv.FormatInt(next.Download.MinSize, 10))
	add("download", "max_size", prev.Download.MaxSize != next.Download.MaxSize, strconv.FormatInt(next.Download.MaxSize, 10))
	add("download", "kinds", !equalStringSlice(prev.Download.Kinds, next.Download.Kinds), fmtStringSlice(next.Download.Kinds))
	add("download", "template", prev.Download.Template != next.Download.Template, fmtString(next.Download.Template))
	add("download", "keep_parts", prev.Download.KeepParts != next.Download.KeepParts, fmtBool(next.Download.KeepParts))
	add("download", "cache_dialogs_hours", prev.Download.CacheDialogsHours != next.Download.CacheDialogsHours, strconv.Itoa(next.Download.CacheDialogsHours))

	return out
}

func equalStringSlice(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func equalInt64Slice(a, b []int64) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func fmtBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func fmtString(v string) string {
	return strconv.Quote(v)
}

func fmtStringSlice(vs []string) string {
	if len(vs) == 0 {
		return "[]"
	}
	parts := make([]string, len(vs))
	for i, s := range vs {
		parts[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func fmtInt64Slice(vs []int64) string {
	if len(vs) == 0 {
		return "[]"
	}
	parts := make([]string, len(vs))
	for i, n := range vs {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// applyTOMLUpdates applies key=value replacements section by section, preserving comments
// and all unrelated lines.
func applyTOMLUpdates(text string, updates []fieldUpdate) string {
	if len(updates) == 0 {
		return text
	}
	trailingNL := strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")

	type keyRef struct {
		section string
		key     string
	}
	pending := make(map[keyRef]string, len(updates))
	order := make([]fieldUpdate, len(updates))
	copy(order, updates)
	for _, u := range updates {
		pending[keyRef{u.section, u.key}] = u.val
	}

	curSection := ""
	// Track last non-blank line index for each section so missing keys can be inserted cleanly.
	sectionEnd := map[string]int{"": -1}
	sectionSeen := map[string]bool{"": true}

	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if sec, ok := parseSectionHeader(trimmed); ok {
			curSection = sec
			sectionSeen[curSection] = true
			sectionEnd[curSection] = i
			continue
		}
		sectionEnd[curSection] = i

		k, rest, ok := splitKeyValue(lines[i])
		if !ok {
			continue
		}
		ref := keyRef{curSection, k}
		newVal, want := pending[ref]
		if !want {
			continue
		}
		delete(pending, ref)

		// Consume continuation lines if the existing value is a multiline array.
		endIdx := i
		if isOpenArray(rest) {
			depth := bracketDelta(rest)
			for depth > 0 && endIdx+1 < len(lines) {
				endIdx++
				depth += bracketDelta(lines[endIdx])
			}
		}

		// Preserve inline trailing comment on single-line entries when present.
		comment := ""
		if endIdx == i {
			comment = extractInlineComment(rest)
		}
		indent := leadingSpaces(lines[i])
		replacement := indent + k + " = " + newVal
		if comment != "" {
			replacement += " " + comment
		}

		lines[i] = replacement
		if endIdx > i {
			lines = append(lines[:i+1], lines[endIdx+1:]...)
			// Adjust recorded section ends after removing continuation lines.
			shift := endIdx - i
			for sec, idx := range sectionEnd {
				if idx > i {
					sectionEnd[sec] = idx - shift
				}
			}
		}
		sectionEnd[curSection] = i
	}

	// Insert any keys that were not present in the existing file.
	for _, u := range order {
		ref := keyRef{u.section, u.key}
		val, still := pending[ref]
		if !still {
			continue
		}
		delete(pending, ref)
		newLine := u.key + " = " + val

		if sectionSeen[u.section] {
			idx := sectionEnd[u.section]
			insertAt := idx + 1
			if insertAt < 0 {
				insertAt = 0
			}
			if insertAt > len(lines) {
				insertAt = len(lines)
			}
			lines = append(lines[:insertAt], append([]string{newLine}, lines[insertAt:]...)...)
			for sec, pos := range sectionEnd {
				if pos >= insertAt {
					sectionEnd[sec] = pos + 1
				}
			}
			sectionEnd[u.section] = insertAt
		} else {
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
				lines = append(lines, "")
			}
			lines = append(lines, "["+u.section+"]", newLine)
			sectionSeen[u.section] = true
			sectionEnd[u.section] = len(lines) - 1
		}
	}

	res := strings.Join(lines, "\n")
	if trailingNL || !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

func parseSectionHeader(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "[[") {
		return "", false
	}
	end := strings.IndexByte(trimmed, ']')
	if end <= 1 {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[end+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return "", false
	}
	return strings.TrimSpace(trimmed[1:end]), true
}

func splitKeyValue(line string) (key, rest string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	eq := strings.IndexByte(trimmed, '=')
	if eq <= 0 {
		return "", "", false
	}
	k := strings.TrimSpace(trimmed[:eq])
	if k == "" || strings.ContainsAny(k, " \t\"'") {
		return "", "", false
	}
	return k, strings.TrimSpace(trimmed[eq+1:]), true
}

func leadingSpaces(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func isOpenArray(val string) bool {
	return strings.HasPrefix(strings.TrimSpace(val), "[") && bracketDelta(val) > 0
}

func bracketDelta(s string) int {
	inDouble, inSingle, escaped := false, false, false
	delta := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '#':
			return delta
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			delta++
		case ']':
			delta--
		}
	}
	return delta
}

func extractInlineComment(val string) string {
	inDouble, inSingle, escaped := false, false, false
	for i := 0; i < len(val); i++ {
		c := val[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(val[i:])
		}
	}
	return ""
}
