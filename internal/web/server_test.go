package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1368129224/tgshelf/internal/bot"
	"github.com/1368129224/tgshelf/internal/config"
	"github.com/1368129224/tgshelf/internal/state"
)

type fakeController struct {
	live      map[string]bot.LiveProgress
	cancelled []string
	cancelErr error
	account   bot.AccountSnapshot
}

func (f *fakeController) LiveProgressSnapshot() map[string]bot.LiveProgress {
	out := make(map[string]bot.LiveProgress, len(f.live))
	for k, v := range f.live {
		out[k] = v
	}
	return out
}

func (f *fakeController) CancelTask(_ context.Context, taskID string) error {
	if f.cancelErr != nil {
		return f.cancelErr
	}
	f.cancelled = append(f.cancelled, taskID)
	return nil
}

func (f *fakeController) AccountInfo(_ context.Context) bot.AccountSnapshot {
	return f.account
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func setupTestServer(t *testing.T, optsFn func(*Options)) (*Server, *httptest.Server, string, *state.Store) {
	t.Helper()
	root := t.TempDir()
	dlRoot := filepath.Join(root, "downloads")
	dataDir := filepath.Join(root, "data")
	cfgPath := filepath.Join(root, "tgshelf_config.toml")
	if err := os.MkdirAll(dlRoot, 0o755); err != nil {
		t.Fatalf("mkdir downloads: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}

	st, err := state.New(filepath.Join(dataDir, "state.json"))
	if err != nil {
		t.Fatalf("state.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfg := &config.Config{
		Debug:        true,
		BotToken:     "123456:SUPER_SECRET_BOT_TOKEN",
		DownloadPath: dlRoot,
		Tags:         []string{"video", "music", "doc"},
		ProxyURL:     "http://user:SUPER_SECRET_PROXY_PASS@127.0.0.1:7890",
		Telegram: config.TelegramConfig{
			APIID:    12345,
			APIHash:  "SUPER_SECRET_API_HASH",
			Identity: config.IdentityTDDesktop,
			Session:  "data/session.json",
		},
		Bot: config.BotConfig{
			MaxConcurrency: 3,
			AllowedUserIDs: []int64{1001},
			AdminUserIDs:   []int64{1001},
		},
		Download: config.DownloadConfig{
			Threads:         4,
			FileConcurrency: 2,
			SkipSame:        true,
			Template:        "{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}",
		},
	}

	opts := Options{
		ConfigPath:   cfgPath,
		Config:       cfg,
		Store:        st,
		StatePath:    filepath.Join(dataDir, "state.json"),
		LogPath:      filepath.Join(dataDir, "tgshelf.log"),
		DownloadRoot: dlRoot,
		StartedAt:    time.Now().Add(-5 * time.Minute),
	}
	if optsFn != nil {
		optsFn(&opts)
	}

	srv, err := New(opts)
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, root, st
}

func TestDashboardAndAuth(t *testing.T) {
	_, ts, _, _ := setupTestServer(t, func(o *Options) {
		o.Username = "admin"
		o.Password = "s3cr3t!"
	})

	// Unauthenticated HTML renders the empty login shell (200), while all data APIs return 401.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "tgshelf 后台管理") {
		t.Fatalf("GET / = %d, want 200 login shell", resp.StatusCode)
	}

	resp, err = http.Get(ts.URL + "/api/overview")
	if err != nil {
		t.Fatalf("GET /api/overview: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/overview without auth = %d, want 401", resp.StatusCode)
	}

	// Session cookie login via /api/auth/login grants access to protected endpoints.
	loginResp, err := http.Post(ts.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"s3cr3t!"}`))
	if err != nil {
		t.Fatalf("POST login: %v", err)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(cookies) == 0 {
		t.Fatalf("login failed: status=%d cookies=%d", loginResp.StatusCode, len(cookies))
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/overview with session cookie: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/overview with session cookie = %d, want 200", resp.StatusCode)
	}

	// Basic Auth still works for API clients & reverse proxies.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	req.SetBasicAuth("admin", "s3cr3t!")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/overview basic auth: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/overview with basic auth = %d, want 200", resp.StatusCode)
	}
}

func TestOverviewStatsAndSecretRedaction(t *testing.T) {
	fc := &fakeController{
		account: bot.AccountSnapshot{
			LoggedIn: true,
			UserID:   999,
			Username: "tester",
			DC:       5,
			Status:   "@tester (ID 999, DC 5)",
		},
	}
	_, ts, root, st := setupTestServer(t, func(o *Options) {
		o.Controller = fc
	})

	dlRoot := filepath.Join(root, "downloads")
	mustWriteFile(t, filepath.Join(dlRoot, "video", "clip1.mp4"), strings.Repeat("a", 2048))
	mustWriteFile(t, filepath.Join(dlRoot, "music", "song.mp3"), strings.Repeat("b", 1024))
	mustWriteFile(t, filepath.Join(dlRoot, ".parts", "inprogress.part"), strings.Repeat("p", 512))
	mustWriteFile(t, filepath.Join(root, "data", "session.json"), "{}")

	now := time.Now()
	_ = st.CreateTask(state.Task{ID: "t-done", Link: "https://t.me/ch/1", Tag: "video", CreatedAt: now.Add(-2 * time.Minute)})
	_ = st.TransitionTask("t-done", state.StateRunning)
	_ = st.TransitionTask("t-done", state.StateDone)
	_ = st.CreateTask(state.Task{ID: "t-pend", Link: "https://t.me/ch/2", Tag: "music", CreatedAt: now.Add(-1 * time.Minute)})
	st.UpsertEntity(state.Entity{Peer: "ch", Title: "Demo Channel"})

	resp, err := http.Get(ts.URL + "/api/overview?refresh=1")
	if err != nil {
		t.Fatalf("GET /api/overview: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d (%s)", resp.StatusCode, raw)
	}

	// Ensure no secrets ever leak into the JSON payload.
	for _, secret := range []string{"SUPER_SECRET_BOT_TOKEN", "SUPER_SECRET_API_HASH", "SUPER_SECRET_PROXY_PASS"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("overview response leaked secret %q", secret)
		}
	}

	var got overviewResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if !got.OK || got.Mode != "bot+web" || !got.SessionOK || got.Entities != 1 {
		t.Errorf("unexpected overview meta: %+v", got)
	}
	if got.Tasks.Total != 2 || got.Tasks.Done != 1 || got.Tasks.Pending != 1 {
		t.Errorf("unexpected task summary: %+v", got.Tasks)
	}
	if !got.Storage.Exists || got.Storage.TotalFiles != 2 || got.Storage.TotalBytes != 3072 {
		t.Errorf("unexpected storage stats: %+v", got.Storage)
	}
	if got.Storage.PartsFiles != 1 || got.Storage.PartsBytes != 512 {
		t.Errorf("unexpected parts stats: files=%d bytes=%d", got.Storage.PartsFiles, got.Storage.PartsBytes)
	}
	if !got.Disk.Available || got.Disk.Total == 0 {
		t.Errorf("expected disk stats to be available: %+v", got.Disk)
	}
}

func TestTasksListFilterCancelAndPurge(t *testing.T) {
	fc := &fakeController{
		live: map[string]bot.LiveProgress{
			"t-run": {
				TaskID:     "t-run",
				BytesDone:  500,
				BytesTotal: 1000,
				ItemsDone:  1,
				ItemsTotal: 2,
				Current:    "video/clip.mp4",
				SpeedBPS:   123456,
			},
		},
	}
	_, ts, _, st := setupTestServer(t, func(o *Options) {
		o.Controller = fc
	})

	now := time.Now()
	_ = st.CreateTask(state.Task{ID: "t-done", Link: "https://t.me/c/1", Tag: "video", CreatedAt: now.Add(-10 * time.Minute)})
	_ = st.TransitionTask("t-done", state.StateRunning)
	_ = st.TransitionTask("t-done", state.StateDone)

	_ = st.CreateTask(state.Task{ID: "t-fail", Link: "https://t.me/c/2", Tag: "doc", Error: "network timeout", CreatedAt: now.Add(-5 * time.Minute)})
	_ = st.TransitionTask("t-fail", state.StateRunning)
	_ = st.TransitionTask("t-fail", state.StateFailed)

	_ = st.CreateTask(state.Task{ID: "t-run", Link: "https://t.me/c/3", Tag: "video", CreatedAt: now.Add(-2 * time.Minute)})
	_ = st.TransitionTask("t-run", state.StateRunning)

	_ = st.CreateTask(state.Task{ID: "t-pend", Link: "https://t.me/c/4", Tag: "music", CreatedAt: now.Add(-1 * time.Minute)})

	// Active filter returns RUNNING first, then PENDING, with live progress attached.
	resp, err := http.Get(ts.URL + "/api/tasks?state=ACTIVE")
	if err != nil {
		t.Fatalf("GET /api/tasks: %v", err)
	}
	var payload struct {
		OK    bool       `json:"ok"`
		Tasks []taskView `json:"tasks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	_ = resp.Body.Close()
	if len(payload.Tasks) != 2 || payload.Tasks[0].ID != "t-run" || payload.Tasks[1].ID != "t-pend" {
		t.Fatalf("unexpected active ordering: %+v", payload.Tasks)
	}
	if payload.Tasks[0].Live == nil || payload.Tasks[0].Live.BytesDone != 500 || !payload.Tasks[0].CanCancel {
		t.Errorf("expected live progress & can_cancel on t-run: %+v", payload.Tasks[0])
	}

	// Cancel running task.
	resp, err = http.Post(ts.URL+"/api/tasks/t-run/cancel", "", nil)
	if err != nil {
		t.Fatalf("POST cancel: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(fc.cancelled) != 1 || fc.cancelled[0] != "t-run" {
		t.Fatalf("cancel failed: status=%d cancelled=%v", resp.StatusCode, fc.cancelled)
	}

	// Purge terminal tasks leaves only non-terminal tasks (t-run + t-pend).
	resp, err = http.Post(ts.URL+"/api/tasks/purge", "", nil)
	if err != nil {
		t.Fatalf("POST purge: %v", err)
	}
	var purgeRes struct {
		OK     bool `json:"ok"`
		Purged int  `json:"purged"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&purgeRes)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || purgeRes.Purged != 2 {
		t.Fatalf("purge response = status %d %+v, want purged=2", resp.StatusCode, purgeRes)
	}
}

func TestFilesBrowseRangeDownloadAndDelete(t *testing.T) {
	_, ts, root, _ := setupTestServer(t, nil)
	dlRoot := filepath.Join(root, "downloads")
	mustWriteFile(t, filepath.Join(dlRoot, "video", "demo.mp4"), "0123456789abcdef")
	mustWriteFile(t, filepath.Join(dlRoot, "doc", "readme.txt"), "hello world")

	// Browse root.
	resp, err := http.Get(ts.URL + "/api/files")
	if err != nil {
		t.Fatalf("GET /api/files: %v", err)
	}
	var listRes struct {
		OK      bool        `json:"ok"`
		Entries []fileEntry `json:"entries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	_ = resp.Body.Close()
	if !listRes.OK || len(listRes.Entries) != 2 || !listRes.Entries[0].IsDir {
		t.Fatalf("unexpected root listing: %+v", listRes)
	}

	// Path traversal must be rejected.
	for _, bad := range []string{"../data", "/etc/passwd", `video\..\secret`} {
		resp, _ := http.Get(ts.URL + "/api/files?path=" + bad)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET /api/files?path=%q status = %d, want 400", bad, resp.StatusCode)
		}
	}

	// Range request on /api/files/raw returns 206 Partial Content.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/files/raw?path=video/demo.mp4", nil)
	req.Header.Set("Range", "bytes=0-3")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET raw range: %v", err)
	}
	chunk, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(chunk) != "0123" {
		t.Fatalf("raw range = status %d body %q, want 206 '0123'", resp.StatusCode, chunk)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("raw Content-Type = %q, want video/mp4", ct)
	}

	// Download sets attachment header.
	resp, err = http.Get(ts.URL + "/api/files/download?path=doc/readme.txt")
	if err != nil {
		t.Fatalf("GET download: %v", err)
	}
	_ = resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") {
		t.Errorf("download Content-Disposition = %q, want attachment", resp.Header.Get("Content-Disposition"))
	}

	// Deleting a directory is refused.
	delDirReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/files?path=video", nil)
	resp, _ = http.DefaultClient.Do(delDirReq)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("DELETE dir status = %d, want 400", resp.StatusCode)
	}

	// Deleting a regular file succeeds.
	delFileReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/files?path=doc/readme.txt", nil)
	resp, _ = http.DefaultClient.Do(delFileReq)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE file status = %d, want 200", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dlRoot, "doc", "readme.txt")); !os.IsNotExist(err) {
		t.Errorf("file still exists after DELETE")
	}
}

func TestLogsEndpointAndWebOnlyMode(t *testing.T) {
	_, ts, root, _ := setupTestServer(t, func(o *Options) {
		o.Store = nil
		o.WebOnly = true
		o.Controller = nil
	})

	logContent := strings.Join([]string{
		`{"level":"info","ts":"2026-12-29T10:00:00+08:00","caller":"main.go:1","msg":"config loaded","path":"/config"}`,
		`{"level":"warn","ts":"2026-12-29T10:01:00+08:00","caller":"bot.go:2","msg":"slow connection"}`,
		`{"level":"error","ts":"2026-12-29T10:02:00+08:00","caller":"dl.go:3","msg":"download failed","err":"timeout"}`,
	}, "\n") + "\n"
	mustWriteFile(t, filepath.Join(root, "data", "tgshelf.log"), logContent)

	resp, err := http.Get(ts.URL + "/api/logs?level=ERROR")
	if err != nil {
		t.Fatalf("GET /api/logs: %v", err)
	}
	var logRes struct {
		OK      bool       `json:"ok"`
		Exists  bool       `json:"exists"`
		Entries []logEntry `json:"entries"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&logRes)
	_ = resp.Body.Close()
	if !logRes.OK || !logRes.Exists || len(logRes.Entries) != 1 || logRes.Entries[0].Msg != "download failed" {
		t.Fatalf("unexpected log response: %+v", logRes)
	}

	// In web-only mode, cancel and purge return 409 Conflict.
	resp, _ = http.Post(ts.URL+"/api/tasks/any/cancel", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("web-only cancel status = %d, want 409", resp.StatusCode)
	}
	resp, _ = http.Post(ts.URL+"/api/tasks/purge", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("web-only purge status = %d, want 409", resp.StatusCode)
	}
}

func TestConfigEditEndpoint(t *testing.T) {
	_, ts, root, _ := setupTestServer(t, nil)
	cfgPath := filepath.Join(root, "tgshelf_config.toml")

	initial := `# important header comment
debug = false
bot_token = "123456:INITIAL_SECRET_TOKEN"
download_path = "./downloads"
tags = ["video", "music"]

[telegram]
identity = "tdesktop"
api_id = 111
api_hash = "INITIAL_API_HASH"
session = "data/session.json"

[bot]
max_concurrency = 3
allowed_user_ids = [1001]
admin_user_ids = [1001]

[download]
threads = 4
file_concurrency = 2
skip_same = true
template = '{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}'
`
	mustWriteFile(t, cfgPath, initial)

	// GET /api/config returns masked secrets and never plaintext bot_token or api_hash.
	resp, err := http.Get(ts.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config status = %d (%s)", resp.StatusCode, raw)
	}
	for _, secret := range []string{"INITIAL_SECRET_TOKEN", "INITIAL_API_HASH"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("GET /api/config leaked plaintext %q", secret)
		}
	}

	// PUT invalid config (threads=99) is rejected with 400 and leaves disk untouched.
	badBody := `{"download_path":"./downloads","tags":["video"],"telegram":{"identity":"tdesktop","api_id":111,"session":"data/session.json"},"bot":{"max_concurrency":3},"download":{"threads":99,"file_concurrency":2}}`
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/config", strings.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT invalid config: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT invalid config status = %d, want 400", resp.StatusCode)
	}

	// PUT valid config omitting bot_token/api_hash preserves existing secrets and comments.
	goodBody := `{
		"debug": true,
		"download_path": "./downloads",
		"tags": ["video", "doc", "clips"],
		"proxy_url": "socks5://127.0.0.1:1080",
		"telegram": {"identity": "tdesktop", "api_id": 111, "session": "data/session.json"},
		"bot": {"max_concurrency": 5, "allowed_user_ids": [1001, 2002], "admin_user_ids": [1001]},
		"download": {"threads": 8, "file_concurrency": 3, "skip_same": true, "kinds": ["video", "photo"], "min_size": 1024, "template": "{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}"}
	}`
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/config", strings.NewReader(goodBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT valid config: %v", err)
	}
	putBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT valid config status = %d (%s)", resp.StatusCode, putBody)
	}

	savedBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	savedText := string(savedBytes)
	if !strings.Contains(savedText, "# important header comment") {
		t.Errorf("saved config lost comment:\n%s", savedText)
	}
	reloaded, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if reloaded.BotToken != "123456:INITIAL_SECRET_TOKEN" || reloaded.Telegram.APIHash != "INITIAL_API_HASH" {
		t.Errorf("omitted secrets were not preserved: token=%q hash=%q", reloaded.BotToken, reloaded.Telegram.APIHash)
	}
	if !reloaded.Debug || reloaded.Bot.MaxConcurrency != 5 || reloaded.Download.Threads != 8 || len(reloaded.Tags) != 3 {
		t.Errorf("saved fields mismatch: %+v", reloaded)
	}
}

func TestAdminPasswordChangeAndPersistence(t *testing.T) {
	_, ts, root, _ := setupTestServer(t, func(o *Options) {
		o.Username = "admin"
		o.Password = "oldpass123"
	})

	doReq := func(method, path, user, pass, body string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if user != "" || pass != "" {
			req.SetBasicAuth(user, pass)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return resp
	}

	// Wrong current password is rejected.
	resp := doReq(http.MethodPost, "/api/auth/password", "admin", "oldpass123",
		`{"current_password":"wrong","new_username":"admin","new_password":"newpass456","confirm_password":"newpass456"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong current password status = %d, want 400", resp.StatusCode)
	}

	// Too short password is rejected.
	resp = doReq(http.MethodPost, "/api/auth/password", "admin", "oldpass123",
		`{"current_password":"oldpass123","new_username":"admin","new_password":"123","confirm_password":"123"}`)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short password status = %d, want 400", resp.StatusCode)
	}

	// Obtain a valid session cookie before changing credentials.
	loginResp, err := http.Post(ts.URL+"/api/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"oldpass123"}`))
	if err != nil {
		t.Fatalf("POST login: %v", err)
	}
	oldCookies := loginResp.Cookies()
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(oldCookies) == 0 {
		t.Fatalf("initial login failed: status=%d", loginResp.StatusCode)
	}

	// Valid change updates both username and password immediately, rotates session secret, and writes web_auth.json.
	resp = doReq(http.MethodPost, "/api/auth/password", "admin", "oldpass123",
		`{"current_password":"oldpass123","new_username":"rootadmin","new_password":"newpass456","confirm_password":"newpass456"}`)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"relogin_required":true`) {
		t.Fatalf("change password status = %d (%s)", resp.StatusCode, body)
	}

	// Existing session cookie issued before the change must be rejected immediately (forced logout).
	oldCookieReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	for _, c := range oldCookies {
		oldCookieReq.AddCookie(c)
	}
	resp, err = http.DefaultClient.Do(oldCookieReq)
	if err != nil {
		t.Fatalf("GET with old cookie: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session cookie after password change = %d, want 401", resp.StatusCode)
	}

	// Old password immediately returns 401; new credentials return 200.
	resp = doReq(http.MethodGet, "/api/auth", "admin", "oldpass123", "")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password after change status = %d, want 401", resp.StatusCode)
	}
	resp = doReq(http.MethodGet, "/api/auth", "rootadmin", "newpass456", "")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new credentials status = %d, want 200", resp.StatusCode)
	}

	// Auth file must store a hash (never plaintext) and survive restart even with old env fallback.
	authPath := filepath.Join(root, "web_auth.json")
	authRaw, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read web_auth.json: %v", err)
	}
	if strings.Contains(string(authRaw), "newpass456") {
		t.Fatalf("web_auth.json leaked plaintext password")
	}

	srv2, err := New(Options{
		ConfigPath:   filepath.Join(root, "tgshelf_config.toml"),
		DownloadRoot: filepath.Join(root, "downloads"),
		Username:     "admin",
		Password:     "oldpass123", // old env fallback must be overridden by web_auth.json
	})
	if err != nil {
		t.Fatalf("web.New restart: %v", err)
	}
	if srv2.auth.verify("admin", "oldpass123") {
		t.Errorf("restarted server still accepted old fallback password")
	}
	if !srv2.auth.verify("rootadmin", "newpass456") {
		t.Errorf("restarted server rejected persisted new password")
	}
}

func TestSystemReloadAndRestartEndpoints(t *testing.T) {
	reloaded := 0
	restarted := make(chan struct{}, 1)
	_, ts, _, st := setupTestServer(t, func(o *Options) {
		o.ReloadFunc = func(context.Context) error {
			reloaded++
			return nil
		}
		o.RestartFunc = func() {
			select {
			case restarted <- struct{}{}:
			default:
			}
		}
	})

	// Reload succeeds when idle.
	resp, err := http.Post(ts.URL+"/api/system/reload", "", nil)
	if err != nil {
		t.Fatalf("POST reload: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || reloaded != 1 {
		t.Fatalf("reload status=%d count=%d, want 200/1", resp.StatusCode, reloaded)
	}

	// With an active task, reload without force returns 409; force=1 proceeds.
	_ = st.CreateTask(state.Task{ID: "active-1", Link: "https://t.me/a/1", Tag: "video"})
	resp, _ = http.Post(ts.URL+"/api/system/reload", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reload with active task status=%d, want 409", resp.StatusCode)
	}
	resp, _ = http.Post(ts.URL+"/api/system/reload?force=1", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || reloaded != 2 {
		t.Fatalf("forced reload status=%d count=%d, want 200/2", resp.StatusCode, reloaded)
	}

	// Restart without force returns 409 when active tasks exist; force=1 triggers RestartFunc.
	resp, _ = http.Post(ts.URL+"/api/system/restart", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("restart with active task status=%d, want 409", resp.StatusCode)
	}
	resp, _ = http.Post(ts.URL+"/api/system/restart?force=1", "", nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("forced restart status=%d, want 200", resp.StatusCode)
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("RestartFunc was not called")
	}
}
