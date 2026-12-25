package web

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrganizeCheckEndpoint(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	orgRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, orgRoot)
	mustWrite(t, filepath.Join(orgRoot, "4星-走光-美女逛超市.mp4"), "x")
	ts := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot})

	cases := []struct {
		name string
		want string
	}{
		{"4星-走光-美女逛超市.mp4", `{"exists":true}`},
		{"4星-走光-美女逛超市-abcdef.mp4", `{"exists":false}`},
		{"../secret.mp4", `{"exists":false}`},
		{"", `{"exists":false}`},
	}
	for _, c := range cases {
		resp, err := http.Get(ts.URL + "/files/check?name=" + url.QueryEscape(c.name))
		if err != nil {
			t.Fatalf("GET check: %v", err)
		}
		body := readAll(t, resp)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || strings.TrimSpace(body) != c.want {
			t.Errorf("check(%q) = %d %q, want 200 %q", c.name, resp.StatusCode, body, c.want)
		}
	}
	// Auth is applied to the new endpoint too.
	ts2 := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: orgRoot, Password: "s3cret"})
	resp, err := http.Get(ts2.URL + "/files/check?name=a.mp4")
	if err != nil {
		t.Fatalf("no-auth check: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no-auth check status = %d, want 401", resp.StatusCode)
	}
}
