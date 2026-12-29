package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1368129224/tgshelf/internal/config"
)

func TestSaveKeepingCommentsPreservesCommentsAndUnknownSections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")

	initial := `# top banner comment
debug = false # keep inline comment
bot_token = "123:OLD"
download_path = "./downloads"
tags = ["video", "music"]

[telegram]
identity = "tdesktop"
session = "data/session.json"

[bot]
max_concurrency = 3
allowed_user_ids = [100]
admin_user_ids = [100]

[download]
threads = 4
file_concurrency = 2
skip_same = true
template = '{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}'

[custom_unknown]
keep_me = "yes"
`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial: %v", err)
	}

	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	cfg.Debug = true
	cfg.Tags = []string{"video", "doc", "clips"}
	cfg.Bot.MaxConcurrency = 6
	cfg.Download.MinSize = 1024
	cfg.Download.Kinds = []string{"video", "photo"}

	if err := config.SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved: %v", err)
	}
	text := string(raw)

	for _, want := range []string{
		"# top banner comment",
		"debug = true # keep inline comment",
		`tags = ["video", "doc", "clips"]`,
		"max_concurrency = 6",
		"min_size = 1024",
		`kinds = ["video", "photo"]`,
		"[custom_unknown]",
		`keep_me = "yes"`,
		`template = '{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}'`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("saved TOML missing %q:\n%s", want, text)
		}
	}

	reloaded, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("reload saved: %v", err)
	}
	if !reloaded.Debug || reloaded.Bot.MaxConcurrency != 6 || reloaded.Download.MinSize != 1024 || len(reloaded.Tags) != 3 {
		t.Errorf("unexpected reloaded config: %+v", reloaded)
	}
}

func TestSaveKeepingCommentsNoOpLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tgshelf_config.toml")
	if err := config.WriteDefault(path); err != nil {
		t.Fatalf("WriteDefault: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read before: %v", err)
	}

	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if err := config.SaveKeepingComments(path, cfg); err != nil {
		t.Fatalf("SaveKeepingComments: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("no-op save modified file")
	}
}
