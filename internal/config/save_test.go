package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSaveKeepingCommentsKeepsComments is the core promise of the function: rewriting a
// value must not drop a single comment, blank line or unknown key.
func TestSaveKeepingCommentsKeepsComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")

	original := `# top comment
debug = false          # verbose logging
bot_token = "old-token"

# download root comment
download_path = "./downloads"
tags = ["video", "music"]
proxy_url = ""

# unknown key must survive
future_option = "keep me"

[telegram]
identity = "tdesktop"
api_id = 0
api_hash = ""
session = "data/session.json"

[bot]
# concurrency comment
max_concurrency = 3
allowed_user_ids = [111]
admin_user_ids = []

[download]
threads = 4  # per-file threads
file_concurrency = 2
skip_same = true
rewrite_ext = false
desc = false
takeout = false
include = []
exclude = []
template = '{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}'
keep_parts = false
cache_dialogs_hours = 6
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Debug = true
	cfg.BotToken = "new-token"
	cfg.Tags = []string{"video", "music", "doc"}
	cfg.Bot.MaxConcurrency = 8
	cfg.Bot.AllowedUserIDs = []int64{111, 222}
	cfg.Download.Threads = 16
	cfg.Download.Takeout = true
	cfg.Download.Include = []string{".mp4", ".mkv"}

	if err := SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	text := string(got)

	// every comment must still be there
	for _, want := range []string{
		"# top comment",
		"# verbose logging",
		"# download root comment",
		"# unknown key must survive",
		"# concurrency comment",
		"# per-file threads",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("comment %q was dropped:\n%s", want, text)
		}
	}

	// values must be updated in place, not duplicated (go-toml encodes strings as
	// single-quoted literals, so build the expectations through the same encoder)
	for _, want := range []string{
		"debug = true  # verbose logging",
		"bot_token = " + enc(t, "new-token"),
		"tags = " + enc(t, []string{"video", "music", "doc"}),
		`future_option = "keep me"`,
		"max_concurrency = 8",
		"allowed_user_ids = [111, 222]",
		"threads = 16  # per-file threads",
		"takeout = true",
		"include = " + enc(t, []string{".mp4", ".mkv"}),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in output:\n%s", want, text)
		}
	}

	// and the result must still parse to the values we set
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v\n%s", err, text)
	}
	if !reloaded.Debug || reloaded.BotToken != "new-token" {
		t.Errorf("reloaded top-level fields wrong: %+v", reloaded)
	}
	if reloaded.Download.Threads != 16 || !reloaded.Download.Takeout {
		t.Errorf("reloaded download fields wrong: %+v", reloaded.Download)
	}
	if len(reloaded.Bot.AllowedUserIDs) != 2 || reloaded.Bot.MaxConcurrency != 8 {
		t.Errorf("reloaded bot fields wrong: %+v", reloaded.Bot)
	}
}

// TestSaveKeepingCommentsInsertsMissingKey covers a key that the user deleted from the
// file: it has to be appended inside its own section, not at the end of the document.
func TestSaveKeepingCommentsInsertsMissingKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")

	original := `# minimal file
bot_token = "tok"
download_path = "./downloads"
tags = ["video"]

[telegram]
identity = "tdesktop"

[download]
threads = 4
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Download.Threads = 8
	cfg.Bot.MaxConcurrency = 5 // [bot] section does not exist at all
	if err := SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	text := readFile(t, path)

	// threads stays inside [download] (no duplicate section headers)
	if strings.Count(text, "[download]") != 1 {
		t.Errorf("expected exactly one [download] header:\n%s", text)
	}
	if !strings.Contains(text, "[bot]\nmax_concurrency = 5") {
		t.Errorf("missing [bot] block:\n%s", text)
	}
	// missing top-level keys are inserted before the first section header
	if strings.Index(text, "proxy_url = ") > strings.Index(text, "[telegram]") {
		t.Errorf("proxy_url landed after [telegram]:\n%s", text)
	}
	if !strings.Contains(text, "proxy_url = ") {
		t.Errorf("proxy_url missing:\n%s", text)
	}
	if !strings.Contains(text, "# minimal file") {
		t.Errorf("comment dropped:\n%s", text)
	}
}

// TestSaveKeepingCommentsLeavesUnchangedValuesAlone is the "no diff noise" guarantee:
// saving a config whose values did not change must not rewrite a single byte, even though
// go-toml would encode strings with different quotes than the user typed.
func TestSaveKeepingCommentsLeavesUnchangedValuesAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")

	// The commented default template contains every key, so a no-op save has nothing to
	// insert either.
	if err := WriteDefault(path); err != nil {
		t.Fatalf("WriteDefault: %v", err)
	}
	original := readFile(t, path)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	if got := readFile(t, path); got != original {
		t.Errorf("file was rewritten even though nothing changed:\n--- got ---\n%s\n--- want ---\n%s", got, original)
	}
}

// TestSaveKeepingCommentsMultilineArray replaces a value spread over several lines and
// leaves the surrounding lines untouched.
func TestSaveKeepingCommentsMultilineArray(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")

	original := `bot_token = "tok"
download_path = "./downloads"
tags = [
  "video",  # keep this one
  "music",
]

[download]
include = [
  ".mp4",
  ".mkv",
]
threads = 4
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Tags = []string{"a", "b"}
	cfg.Download.Include = []string{".webm"}
	if err := SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	text := readFile(t, path)
	if !strings.Contains(text, "tags = "+enc(t, []string{"a", "b"})) {
		t.Errorf("tags not collapsed:\n%s", text)
	}
	if !strings.Contains(text, "include = "+enc(t, []string{".webm"})) {
		t.Errorf("include not collapsed:\n%s", text)
	}
	if !strings.Contains(text, "threads = 4") {
		t.Errorf("threads line lost:\n%s", text)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v\n%s", err, text)
	}
	if len(reloaded.Tags) != 2 || reloaded.Tags[0] != "a" {
		t.Errorf("reloaded tags wrong: %v", reloaded.Tags)
	}
	if len(reloaded.Download.Include) != 1 || reloaded.Download.Include[0] != ".webm" {
		t.Errorf("reloaded include wrong: %v", reloaded.Download.Include)
	}
}

// TestSaveKeepingCommentsMissingFile seeds the commented default template.
func TestSaveKeepingCommentsMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fresh.toml")

	cfg, err := Load(writeConfig(t, dir, ""))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.BotToken = "fresh-token"
	if err := SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	text := readFile(t, path)
	if !strings.Contains(text, "# tgshelf configuration template") {
		t.Errorf("default template comments missing:\n%s", text)
	}
	if !strings.Contains(text, "bot_token = "+enc(t, "fresh-token")) {
		t.Errorf("value not written:\n%s", text)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("reload: %v\n%s", err, text)
	}
	if reloaded.BotToken != "fresh-token" {
		t.Errorf("reloaded bot_token = %q", reloaded.BotToken)
	}
}

// TestEncodeTOMLValue pins the value encodings the web form relies on.
func TestEncodeTOMLValue(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{true, "true"},
		{4, "4"},
		{int64(1024), "1024"},
		{"plain", `'plain'`},
		{"with \"quotes\"", `'with "quotes"'`},
		{"it's", `"it's"`},
		{[]string{}, "[]"},
		{[]string{"video", "music"}, `['video', 'music']`},
		{[]int64{1, 2}, "[1, 2]"},
		{`{{ .DialogID }}_{{ .MessageID }}`, `'{{ .DialogID }}_{{ .MessageID }}'`},
	}
	for _, c := range cases {
		got, err := encodeTOMLValue(c.in)
		if err != nil {
			t.Fatalf("encodeTOMLValue(%v): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("encodeTOMLValue(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// enc encodes a value exactly the way SaveKeepingComments does, so assertions do not
// depend on the encoder's quoting style.
func enc(t *testing.T, v any) string {
	t.Helper()
	s, err := encodeTOMLValue(v)
	if err != nil {
		t.Fatalf("encodeTOMLValue(%v): %v", v, err)
	}
	return s
}

// writeConfig writes a minimal valid config into dir and returns its path.
func writeConfig(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "tgshelf_config.toml")
	if content == "" {
		content = "bot_token = \"tok\"\ndownload_path = \"./downloads\"\ntags = [\"video\"]\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}
