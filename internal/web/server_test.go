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

	// Unauthenticated HTML and API must both return 401.
	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET / without auth = %d, want 401", resp.StatusCode)
	}

	resp, err = http.Get(ts.URL + "/api/overview")
	if err != nil {
		t.Fatalf("GET /api/overview: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/overview without auth = %d, want 401", resp.StatusCode)
	}

	// Authenticated request succeeds.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
	req.SetBasicAuth("admin", "s3cr3t!")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET / auth: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / with auth = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "tgshelf 后台管理") {
		t.Errorf("dashboard HTML missing title")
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
