package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeleteFileEndpoint(t *testing.T) {
	dir := t.TempDir()
	dlRoot := filepath.Join(dir, "downloads")
	cfgPath := testConfig(t, dir, dlRoot)
	orgRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, orgRoot)
	mustMkdirAll(t, filepath.Join(dlRoot, "sub"))
	mustWrite(t, filepath.Join(dlRoot, "a.mp4"), "a")
	mustWrite(t, filepath.Join(dlRoot, "sub", "b.mp4"), "b")
	mustWrite(t, filepath.Join(dir, "outside.txt"), "keep")

	ts := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot})

	post := func(path string) (*http.Response, string) {
		resp, err := http.PostForm(ts.URL+"/files/delete", url.Values{"path": {path}})
		if err != nil {
			t.Fatalf("POST delete(%q): %v", path, err)
		}
		body := readAll(t, resp)
		_ = resp.Body.Close()
		return resp, body
	}

	// Regular file inside the root is removed.
	resp, _ := post("a.mp4")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete a.mp4 status = %d, want 200", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dlRoot, "a.mp4")); !os.IsNotExist(err) {
		t.Fatalf("a.mp4 still exists after delete: %v", err)
	}

	// Nested file also works.
	resp, _ = post("sub/b.mp4")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("delete sub/b.mp4 status = %d, want 200", resp.StatusCode)
	}

	// Traversal, empty path and directories are refused.
	for _, bad := range []string{"../outside.txt", "", ".", "sub"} {
		resp, _ = post(bad)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("delete(%q) status = %d, want 400", bad, resp.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "outside.txt")); err != nil {
		t.Errorf("outside.txt was touched: %v", err)
	}

	// Auth protects deletion too.
	tsAuth := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot, Password: "s3cret"})
	r, err := http.PostForm(tsAuth.URL+"/files/delete", url.Values{"path": {"outside.txt"}})
	if err != nil {
		t.Fatalf("no-auth delete: %v", err)
	}
	defer func() { _ = r.Body.Close() }()
	if r.StatusCode != http.StatusUnauthorized {
		t.Errorf("no-auth delete status = %d, want 401", r.StatusCode)
	}

	// Sanity: JSON response is JSON when requested via XHR header.
	mustWrite(t, filepath.Join(dlRoot, "c.mp4"), "c")
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/files/delete", strings.NewReader("path=c.mp4"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	hr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("xhr delete: %v", err)
	}
	defer func() { _ = hr.Body.Close() }()
	if ct := hr.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("xhr delete Content-Type = %q, want application/json", ct)
	}
}
