package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

// testConfig writes a commented config file into dir and returns its path.
func testConfig(t *testing.T, dir, downloadPath string) string {
	t.Helper()
	path := filepath.Join(dir, "tgshelf_config.toml")
	content := `# keep me
bot_token = "tok-123"
download_path = ` + quoteTOML(downloadPath) + `
tags = ["video", "music"]
proxy_url = ""

[telegram]
identity = "tdesktop"
api_id = 0
api_hash = ""
session = "data/session.json"

[bot]
max_concurrency = 3
allowed_user_ids = []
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
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func quoteTOML(s string) string { return "'" + strings.ReplaceAll(s, "'", "") + "'" }

func newTestServer(t *testing.T, opts Options) *httptest.Server {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = zap.NewNop()
	}
	s, err := New(opts)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

// TestConfigPageRenders checks that the form is prefilled from the file on disk.
func TestConfigPageRenders(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/config")
	if err != nil {
		t.Fatalf("GET /config: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := readAll(t, resp)
	for _, want := range []string{"tok-123", "threads", "file_concurrency", "video"} {
		if !strings.Contains(body, want) {
			t.Errorf("config page is missing %q", want)
		}
	}
}

// TestConfigPostSavesKeepingComments is the end-to-end promise of the config editor: a
// submitted form updates the values on disk and leaves the file's comments intact.
func TestConfigPostSavesKeepingComments(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	form := url.Values{
		"bot_token":                    {"tok-456"},
		"download_path":                {filepath.Join(dir, "downloads")},
		"tags":                         {"video\nmusic\ndoc"},
		"proxy_url":                    {""},
		"telegram.identity":            {"tdesktop"},
		"telegram.api_id":              {"0"},
		"telegram.api_hash":            {""},
		"telegram.session":             {"data/session.json"},
		"bot.max_concurrency":          {"6"},
		"bot.allowed_user_ids":         {"111, 222"},
		"bot.admin_user_ids":           {""},
		"download.threads":             {"12"},
		"download.file_concurrency":    {"3"},
		"download.skip_same":           {"on"},
		"download.template":            {"{{ .DialogID }}_{{ .FileName }}"},
		"download.cache_dialogs_hours": {"6"},
		"download.min_size":            {"0"},
		"download.max_size":            {"0"},
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.PostForm(ts.URL+"/config", form)
	if err != nil {
		t.Fatalf("POST /config: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusSeeOther {
		body := readAll(t, resp)
		t.Fatalf("status = %d, want 303; body:\n%s", resp.StatusCode, body)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	text := string(raw)

	for _, want := range []string{
		"# keep me",
		"# per-file threads",
		"bot_token = 'tok-456'",
		"threads = 12  # per-file threads",
		"max_concurrency = 6",
		"allowed_user_ids = [111, 222]",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("saved config is missing %q:\n%s", want, text)
		}
	}
}

// TestConfigPostRejectsInvalid checks that a failing validation keeps the user on the
// form with an error list instead of writing a broken file.
func TestConfigPostRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	form := url.Values{
		"bot_token":                 {""}, // invalid: required
		"download_path":             {filepath.Join(dir, "downloads")},
		"tags":                      {"video"},
		"telegram.identity":         {"tdesktop"},
		"bot.max_concurrency":       {"3"},
		"download.threads":          {"4"},
		"download.file_concurrency": {"2"},
	}
	resp, err := http.PostForm(ts.URL+"/config", form)
	if err != nil {
		t.Fatalf("POST /config: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (form with errors)", resp.StatusCode)
	}
	body := readAll(t, resp)
	if !strings.Contains(body, "bot_token") {
		t.Errorf("error list does not mention bot_token:\n%s", body)
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("config file was modified despite a validation error")
	}
}

// TestFilesBrowse lists a real directory tree and checks sorting plus the summary line.
func TestFilesBrowse(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "clip.mp4"), "hello world")
	mustWrite(t, filepath.Join(root, "video", "notes.txt"), "x")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/files")
	if err != nil {
		t.Fatalf("GET /files: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body := readAll(t, resp)

	if !strings.Contains(body, "video") {
		t.Errorf("root listing is missing the video directory:\n%s", body)
	}

	// Drill down into the subdirectory.
	resp2, err := http.Get(ts.URL + "/files?path=video")
	if err != nil {
		t.Fatalf("GET /files?path=video: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	body2 := readAll(t, resp2)
	for _, want := range []string{"clip.mp4", "notes.txt", "11 B", "2 个文件"} {
		if !strings.Contains(body2, want) {
			t.Errorf("subdirectory listing is missing %q:\n%s", want, body2)
		}
	}
}

// TestFilesTraversalRejected makes sure a crafted path cannot leave the download root.
func TestFilesTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, root)
	mustWrite(t, filepath.Join(dir, "secret.txt"), "top secret")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	for _, bad := range []string{"../", "..%2F", "../../", "/etc", "video/../../"} {
		resp, err := http.Get(ts.URL + "/files?path=" + bad)
		if err != nil {
			t.Fatalf("GET /files?path=%s: %v", bad, err)
		}
		body := readAll(t, resp)
		_ = resp.Body.Close()
		if strings.Contains(body, "secret.txt") {
			t.Errorf("path %q leaked a file outside the download root", bad)
		}
	}
}

// TestDownloadServesFile checks the download endpoint returns the file content.
func TestDownloadServesFile(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "clip.mp4"), "video-bytes")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/files/download?path=video/clip.mp4")
	if err != nil {
		t.Fatalf("GET download: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if body := readAll(t, resp); body != "video-bytes" {
		t.Errorf("body = %q, want %q", body, "video-bytes")
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "clip.mp4") {
		t.Errorf("Content-Disposition = %q, want it to name the file", cd)
	}

	// A directory is not downloadable.
	resp2, err := http.Get(ts.URL + "/files/download?path=video")
	if err != nil {
		t.Fatalf("GET download dir: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode == http.StatusOK {
		t.Errorf("directory download returned 200")
	}
}

// TestBasicAuth checks that a password protects every endpoint.
func TestBasicAuth(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath, Password: "s3cret"})

	resp, err := http.Get(ts.URL + "/config")
	if err != nil {
		t.Fatalf("GET /config: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without credentials = %d, want 401", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/config", nil)
	req.SetBasicAuth("admin", "s3cret")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /config with credentials: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("status with credentials = %d, want 200", resp2.StatusCode)
	}
}

// TestListDirSortingAndBreadcrumbs covers the pure listing logic: directories before
// files, breadcrumbs and parent links.
func TestListDirSortingAndBreadcrumbs(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "video", "sub"))
	mustWrite(t, filepath.Join(root, "video", "b.mp4"), "b")
	mustWrite(t, filepath.Join(root, "video", "a.mp4"), "a")
	mustWrite(t, filepath.Join(root, "zzz.txt"), "z")

	l, err := ListDir(root, "video")
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	if l.RelPath != "video" || l.ParentRel != "" {
		t.Errorf("paths wrong: rel=%q parent=%q", l.RelPath, l.ParentRel)
	}
	if len(l.Parts) != 1 || l.Parts[0].RelPath != "video" {
		t.Errorf("breadcrumbs wrong: %+v", l.Parts)
	}
	if len(l.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(l.Entries))
	}
	if !l.Entries[0].IsDir || l.Entries[0].Name != "sub" {
		t.Errorf("first entry should be the sub directory, got %+v", l.Entries[0])
	}
	if l.Entries[1].Name != "a.mp4" || l.Entries[2].Name != "b.mp4" {
		t.Errorf("files are not sorted: %q, %q", l.Entries[1].Name, l.Entries[2].Name)
	}
	if l.Files != 2 || l.TotalSize != 2 {
		t.Errorf("summary wrong: files=%d size=%d", l.Files, l.TotalSize)
	}

	// A deeper level gets a parent link.
	l2, err := ListDir(root, "video/sub")
	if err != nil {
		t.Fatalf("ListDir sub: %v", err)
	}
	if l2.ParentRel != "video" {
		t.Errorf("parent = %q, want video", l2.ParentRel)
	}
	if len(l2.Parts) != 2 {
		t.Errorf("breadcrumbs = %+v, want 2 parts", l2.Parts)
	}
}

// TestFormatHelpers pins the small template helpers.
func TestFormatHelpers(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{999, "999 B"},
		{1024, "1.0 KiB"},
		{1024 * 1024, "1.0 MiB"},
		{3 * 1024 * 1024 * 1024, "3.0 GiB"},
	}
	for _, c := range cases {
		if got := formatBytes(c.in); got != c.want {
			t.Errorf("formatBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := formatTime(time.Time{}); got != "-" {
		t.Errorf("formatTime(zero) = %q", got)
	}
	if got := joinInts([]int64{1, 22, 333}); got != "1, 22, 333" {
		t.Errorf("joinInts = %q", got)
	}
}

// TestConfigCategoryHints locks the "?" next to every category heading: each section must
// ship a button plus the tooltip it points at, otherwise a hint silently disappears.
func TestConfigCategoryHints(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/config")
	if err != nil {
		t.Fatalf("GET /config: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := readAll(t, resp)

	if got := strings.Count(body, `class="q"`); got != 5 {
		t.Errorf("hint buttons = %d, want 5 (one per category)", got)
	}
	for _, id := range []string{"tip-basic", "tip-telegram", "tip-bot", "tip-organize", "tip-download"} {
		if !strings.Contains(body, `aria-describedby="`+id+`"`) {
			t.Errorf("no hint button points at %q", id)
		}
		if !strings.Contains(body, `id="`+id+`" role="tooltip"`) {
			t.Errorf("tooltip %q is missing", id)
		}
	}
	// The organise hint documents the template placeholders, which must survive escaping.
	if !strings.Contains(body, "{{ .Tag }}") {
		t.Error("organize hint lost the template placeholders")
	}
}

// --- helpers ---

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return string(buf)
}
