package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stateResponse is the JSON shape the state endpoints answer with.
type stateResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Updated int    `json:"updated"`
	Stars   int    `json:"stars"`
	Watched bool   `json:"watched"`
	Scanned int    `json:"scanned"`
	Root    string `json:"root"`
	Moved   []struct {
		Path  string `json:"path"`
		Name  string `json:"name"`
		Error string `json:"error"`
	} `json:"moved"`
	Failed []struct {
		Path  string `json:"path"`
		Name  string `json:"name"`
		Error string `json:"error"`
	} `json:"failed"`
}

func postForm(t *testing.T, ts *http.Client, base, endpoint string, form url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := ts.PostForm(base+endpoint, form)
	if err != nil {
		t.Fatalf("POST %s: %v", endpoint, err)
	}
	body := readAll(t, resp)
	_ = resp.Body.Close()
	return resp, body
}

func decodeState(t *testing.T, body string) stateResponse {
	t.Helper()
	var out stateResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return out
}

// TestPanelStateRateAndWatched covers the server-side rating and "watched" flag: they are
// persisted next to the config and survive a panel restart.
func TestPanelStateRateAndWatched(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(dlRoot, "video"))
	mustWrite(t, filepath.Join(dlRoot, "video", "a.mp4"), "a")
	mustWrite(t, filepath.Join(dlRoot, "video", "b.mp4"), "b")
	cfgPath := testConfig(t, dir, dlRoot)
	client := &http.Client{}

	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, body := postForm(t, client, ts.URL, "/files/rate", url.Values{
		"path": {"video/a.mp4"}, "stars": {"3"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rate status = %d (%s)", resp.StatusCode, body)
	}
	if got := decodeState(t, body); !got.OK || got.Stars != 3 || got.Updated != 1 {
		t.Fatalf("rate response = %+v", got)
	}

	resp, body = postForm(t, client, ts.URL, "/files/watched", url.Values{
		"path": {"video/a.mp4"}, "watched": {"1"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("watched status = %d (%s)", resp.StatusCode, body)
	}
	if got := decodeState(t, body); !got.OK || !got.Watched {
		t.Fatalf("watched response = %+v", got)
	}

	// The listing renders the saved state, so a reload shows it without any client state.
	page := getBody(t, ts.URL+"/files?path=video")
	if !strings.Contains(page, `data-stars="3"`) {
		t.Errorf("listing does not carry the saved rating")
	}
	if !strings.Contains(page, `data-watched="1"`) {
		t.Errorf("listing does not carry the watched flag")
	}
	if !strings.Contains(page, "★★★☆☆") {
		t.Errorf("listing does not render the rating stars")
	}

	// A second panel sharing the config directory sees the same state.
	ts2 := newTestServer(t, Options{ConfigPath: cfgPath})
	if page2 := getBody(t, ts2.URL+"/files?path=video"); !strings.Contains(page2, `data-stars="3"`) {
		t.Errorf("state did not survive a restart")
	}

	// Bad input is refused.
	for _, tc := range []struct {
		endpoint string
		form     url.Values
	}{
		{"/files/rate", url.Values{"path": {"video/a.mp4"}, "stars": {"9"}}},
		{"/files/rate", url.Values{"path": {"../escape"}, "stars": {"3"}}},
		{"/files/rate", url.Values{"stars": {"3"}}},
		{"/files/watched", url.Values{"path": {"video/a.mp4"}}},
		{"/files/watched", url.Values{"path": {".."}, "watched": {"1"}}},
	} {
		resp, _ := postForm(t, client, ts.URL, tc.endpoint, tc.form)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s %v status = %d, want 400", tc.endpoint, tc.form, resp.StatusCode)
		}
	}

	// Clearing the rating and un-watching drops the entry again.
	if _, body := postForm(t, client, ts.URL, "/files/rate", url.Values{
		"path": {"video/a.mp4"}, "stars": {"0"},
	}); decodeState(t, body).Stars != 0 {
		t.Errorf("clearing the rating failed: %s", body)
	}
	if _, body := postForm(t, client, ts.URL, "/files/watched", url.Values{
		"path": {"video/a.mp4"}, "watched": {"0"},
	}); decodeState(t, body).Watched {
		t.Errorf("clearing the watched flag failed: %s", body)
	}
	raw, err := os.ReadFile(filepath.Join(dir, DefaultStateFile))
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	if strings.Contains(string(raw), "video/a.mp4") {
		t.Errorf("empty entry was not dropped: %s", raw)
	}

	// Auth protects the state too.
	tsAuth := newTestServer(t, Options{ConfigPath: cfgPath, Password: "s3cret"})
	resp, _ = postForm(t, client, tsAuth.URL, "/files/rate", url.Values{"path": {"video/b.mp4"}, "stars": {"5"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no-auth rate status = %d, want 401", resp.StatusCode)
	}
}

// TestOrganizeWatchedEndpoint checks that only the watched videos below the given
// directory are moved, that the saved rating ends up in the file name, and that the state
// of a moved file is dropped.
func TestOrganizeWatchedEndpoint(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	orgRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(dlRoot, "tags", "x"))
	mustMkdirAll(t, orgRoot)
	mustWrite(t, filepath.Join(dlRoot, "tags", "x", "a.mp4"), "a")
	mustWrite(t, filepath.Join(dlRoot, "tags", "x", "b.mp4"), "b")
	mustWrite(t, filepath.Join(dlRoot, "tags", "x", "c.mp4"), "c")
	mustWrite(t, filepath.Join(dlRoot, "tags", "x", "d.mp3"), "d")

	cfgPath := testConfig(t, dir, dlRoot)
	ts := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot})
	client := &http.Client{}

	for _, p := range []string{"tags/x/a.mp4", "tags/x/b.mp4", "tags/x/d.mp3"} {
		if resp, body := postForm(t, client, ts.URL, "/files/watched", url.Values{
			"path": {p}, "watched": {"1"},
		}); resp.StatusCode != http.StatusOK {
			t.Fatalf("watched %s: %d %s", p, resp.StatusCode, body)
		}
	}
	if resp, body := postForm(t, client, ts.URL, "/files/rate", url.Values{
		"path": {"tags/x/a.mp4"}, "stars": {"2"},
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("rate: %d %s", resp.StatusCode, body)
	}

	resp, body := postForm(t, client, ts.URL, "/files/organize-watched", url.Values{
		"dir": {"tags/x"}, "target_subdir": {"done"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("organize-watched status = %d (%s)", resp.StatusCode, body)
	}
	got := decodeState(t, body)
	if got.Scanned != 2 || len(got.Moved) != 2 || len(got.Failed) != 0 {
		t.Fatalf("organize-watched response = %+v (%s)", got, body)
	}

	// Watched videos moved, with the saved rating in the name and the chosen subdirectory.
	for _, want := range []string{"2星-x-a.mp4", "4星-x-b.mp4"} {
		if _, err := os.Stat(filepath.Join(orgRoot, "done", want)); err != nil {
			t.Errorf("expected %s in the organise root: %v", want, err)
		}
	}
	// The unwatched video and the watched audio stay where they are.
	for _, keep := range []string{"tags/x/c.mp4", "tags/x/d.mp3"} {
		if _, err := os.Stat(filepath.Join(dlRoot, keep)); err != nil {
			t.Errorf("%s should not have been moved: %v", keep, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dlRoot, "tags", "x", "a.mp4")); !os.IsNotExist(err) {
		t.Errorf("source file still exists: %v", err)
	}

	// The state of a moved file is gone, so a second run finds nothing to do.
	raw, err := os.ReadFile(filepath.Join(dir, DefaultStateFile))
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	if strings.Contains(string(raw), "tags/x/a.mp4") || strings.Contains(string(raw), "tags/x/b.mp4") {
		t.Errorf("moved files kept their state: %s", raw)
	}

	_, body = postForm(t, client, ts.URL, "/files/organize-watched", url.Values{"dir": {"tags/x"}})
	if again := decodeState(t, body); again.Scanned != 0 || len(again.Moved) != 0 {
		t.Errorf("second run moved something: %+v", again)
	}
}

// TestOrganizeBatchEndpoint checks the multi-select batch action, including a bad path.
func TestOrganizeBatchEndpoint(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	orgRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(dlRoot, "video"))
	mustMkdirAll(t, orgRoot)
	mustWrite(t, filepath.Join(dlRoot, "video", "a.mp4"), "a")
	mustWrite(t, filepath.Join(dlRoot, "video", "b.mp4"), "b")

	cfgPath := testConfig(t, dir, dlRoot)
	ts := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot})
	client := &http.Client{}

	resp, body := postForm(t, client, ts.URL, "/files/organize-batch", url.Values{
		"path": {"video/a.mp4", "video/b.mp4", "../escape.mp4"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("organize-batch status = %d (%s)", resp.StatusCode, body)
	}
	got := decodeState(t, body)
	if len(got.Moved) != 2 || len(got.Failed) != 1 {
		t.Fatalf("organize-batch response = %+v (%s)", got, body)
	}
	if got.Failed[0].Path != "../escape.mp4" {
		t.Errorf("unexpected failure entry: %+v", got.Failed[0])
	}
	for _, want := range []string{"4星-video-a.mp4", "4星-video-b.mp4"} {
		if _, err := os.Stat(filepath.Join(orgRoot, want)); err != nil {
			t.Errorf("expected %s in the organise root: %v", want, err)
		}
	}

	// The random suffix keeps two identically named files apart.
	mustWrite(t, filepath.Join(dlRoot, "video", "c.mp4"), "c")
	mustWrite(t, filepath.Join(dlRoot, "video", "d.mp4"), "d")
	_, body = postForm(t, client, ts.URL, "/files/organize-batch", url.Values{
		"path": {"video/c.mp4", "video/d.mp4"}, "suffix": {"1"},
	})
	if got := decodeState(t, body); len(got.Moved) != 2 || len(got.Failed) != 0 {
		t.Fatalf("suffix run = %+v (%s)", got, body)
	}
	entries, err := os.ReadDir(orgRoot)
	if err != nil {
		t.Fatalf("read organise root: %v", err)
	}
	suffixed := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "4星-video-") && strings.Contains(e.Name(), "-") && !strings.HasSuffix(e.Name(), "a.mp4") && !strings.HasSuffix(e.Name(), "b.mp4") {
			suffixed++
		}
	}
	if suffixed != 2 {
		t.Errorf("expected two suffixed names, got %d (%v)", suffixed, entries)
	}
}

// TestSetOrganizeRootEndpoint checks the mobile client's "设置整理目标路径": the config is
// rewritten in place, comments included.
func TestSetOrganizeRootEndpoint(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	mustMkdirAll(t, dlRoot)
	cfgPath := testConfig(t, dir, dlRoot)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})
	client := &http.Client{}

	target := filepath.Join(dir, "library")
	resp, body := postForm(t, client, ts.URL, "/files/organize-root", url.Values{"path": {target}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("organize-root status = %d (%s)", resp.StatusCode, body)
	}
	if got := decodeState(t, body); !got.OK || got.Root != target {
		t.Fatalf("organize-root response = %+v", got)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(raw), "# keep me") {
		t.Errorf("comments were lost: %s", raw)
	}
	if !strings.Contains(string(raw), target) {
		t.Errorf("organize path was not written: %s", raw)
	}

	for _, bad := range []string{"", "   "} {
		resp, _ := postForm(t, client, ts.URL, "/files/organize-root", url.Values{"path": {bad}})
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("empty path status = %d, want 400", resp.StatusCode)
		}
	}
}

// TestMobileClientAndPWAAssets covers the phone client and the assets that make it
// installable.
func TestMobileClientAndPWAAssets(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(dlRoot, "video"))
	mustWrite(t, filepath.Join(dlRoot, "video", "a.mp4"), "a")
	cfgPath := testConfig(t, dir, dlRoot)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	page := getBody(t, ts.URL+"/m?path=video")
	for _, want := range []string{
		`id="m-app"`, `id="m-video"`, `id="m-stars"`, `id="m-organize"`,
		`id="m-settings-toggle"`, `id="m-root"`, `id="m-dest"`,
		`data-path="video/a.mp4"`, `整理已观看视频`, `设置整理目标路径`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("mobile page is missing %q", want)
		}
	}

	// The PC workspace keeps its own markup, now with the checkbox and the two tags.
	pc := getBody(t, ts.URL+"/files?path=video")
	for _, want := range []string{`class="pick"`, `class="seentag`, `id="sel-all"`, `id="batch-organize"`} {
		if !strings.Contains(pc, want) {
			t.Errorf("workspace page is missing %q", want)
		}
	}

	resp, err := http.Get(ts.URL + "/manifest.webmanifest")
	if err != nil {
		t.Fatalf("GET manifest: %v", err)
	}
	manifest := readAll(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(manifest, `"start_url": "/m"`) {
		t.Errorf("manifest = %d %s", resp.StatusCode, manifest)
	}

	resp, err = http.Get(ts.URL + "/sw.js")
	if err != nil {
		t.Fatalf("GET sw.js: %v", err)
	}
	sw := readAll(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(sw, "tgshelf-shell-v1") {
		t.Errorf("sw.js = %d %s", resp.StatusCode, sw)
	}

	for _, name := range []string{"192.png", "512.png", "maskable-512.png", "180.png"} {
		resp, err := http.Get(ts.URL + "/icons/" + name)
		if err != nil {
			t.Fatalf("GET /icons/%s: %v", name, err)
		}
		body := readAll(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("/icons/%s status = %d", name, resp.StatusCode)
			continue
		}
		if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
			t.Errorf("/icons/%s Content-Type = %q", name, ct)
		}
		if !strings.HasPrefix(body, "\x89PNG") {
			t.Errorf("/icons/%s is not a PNG", name)
		}
	}

	for _, bad := range []string{"evil.png", "99999.png", "0.png", "a.png"} {
		resp, err := http.Get(ts.URL + "/icons/" + bad)
		if err != nil {
			t.Fatalf("GET /icons/%s: %v", bad, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("/icons/%s status = %d, want 404", bad, resp.StatusCode)
		}
	}

	// Browsers fetch the installability assets without the page's credentials, so they
	// must stay reachable while the data behind them stays protected.
	tsAuth := newTestServer(t, Options{ConfigPath: cfgPath, Password: "s3cret"})
	for _, open := range []string{"/manifest.webmanifest", "/sw.js", "/icons/192.png", "/favicon.ico"} {
		resp, err := http.Get(tsAuth.URL + open)
		if err != nil {
			t.Fatalf("GET %s: %v", open, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("unauthenticated GET %s status = %d, want 200", open, resp.StatusCode)
		}
	}
	for _, guarded := range []string{"/m", "/files", "/files/raw?path=video/a.mp4"} {
		resp, err := http.Get(tsAuth.URL + guarded)
		if err != nil {
			t.Fatalf("GET %s: %v", guarded, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauthenticated GET %s status = %d, want 401", guarded, resp.StatusCode)
		}
	}
}

// getBody fetches a page and fails the test unless it answers 200.
func getBody(t *testing.T, rawURL string) string {
	t.Helper()
	resp, err := http.Get(rawURL)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	body := readAll(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d (%s)", rawURL, resp.StatusCode, body)
	}
	return body
}
