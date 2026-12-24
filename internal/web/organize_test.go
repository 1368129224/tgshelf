package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// TestMediaKindAndContentType pins the playable extension table.
func TestMediaKindAndContentType(t *testing.T) {
	cases := []struct {
		name string
		kind string
		mime string
	}{
		{"clip.mp4", "video", "video/mp4"},
		{"CLIP.MP4", "video", "video/mp4"},
		{"a.webm", "video", "video/webm"},
		{"b.mkv", "video", "video/x-matroska"},
		{"song.mp3", "audio", "audio/mpeg"},
		{"song.flac", "audio", "audio/flac"},
		{"song.opus", "audio", "audio/ogg"},
		{"readme.txt", "", ""},
		{"archive.zip", "", ""},
	}
	for _, c := range cases {
		if got := MediaKind(c.name); got != c.kind {
			t.Errorf("MediaKind(%q) = %q, want %q", c.name, got, c.kind)
		}
		if got := ContentTypeFor(c.name); got != c.mime {
			t.Errorf("ContentTypeFor(%q) = %q, want %q", c.name, got, c.mime)
		}
	}
}

// TestListDirFillsMedia checks that the browser knows which rows get a player.
func TestListDirFillsMedia(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "clip.mp4"), "x")
	mustWrite(t, filepath.Join(root, "video", "song.mp3"), "y")
	mustWrite(t, filepath.Join(root, "video", "notes.txt"), "z")

	l, err := ListDir(root, "video")
	if err != nil {
		t.Fatalf("ListDir: %v", err)
	}
	kinds := map[string]string{}
	for _, e := range l.Entries {
		kinds[e.Name] = e.Media
	}
	if kinds["clip.mp4"] != "video" || kinds["song.mp3"] != "audio" || kinds["notes.txt"] != "" {
		t.Errorf("media kinds wrong: %+v", kinds)
	}
}

// TestRawServesInlineWithRange checks the playback endpoint: inline disposition, the exact
// MIME type, and byte-range support (needed for seeking).
func TestRawServesInlineWithRange(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(root, "video"))
	payload := "0123456789abcdef"
	mustWrite(t, filepath.Join(root, "video", "clip.mp4"), payload)

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/files/raw?path=video/clip.mp4")
	if err != nil {
		t.Fatalf("GET raw: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q, want video/mp4", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("Content-Disposition = %q, want inline", cd)
	}
	if body := readAll(t, resp); body != payload {
		t.Errorf("body = %q, want %q", body, payload)
	}

	// Range request: must return 206 with the requested slice.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/files/raw?path=video/clip.mp4", nil)
	req.Header.Set("Range", "bytes=4-7")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET raw with range: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusPartialContent {
		t.Errorf("range status = %d, want 206", resp2.StatusCode)
	}
	if body := readAll(t, resp2); body != "4567" {
		t.Errorf("range body = %q, want 4567", body)
	}
}

// TestPlayPageRendersPlayer checks the video and audio pages, and that a non-media file
// is redirected back to the listing instead of getting an empty <video> element.
func TestPlayPageRendersPlayer(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "clip.mp4"), "video-bytes")
	mustWrite(t, filepath.Join(root, "video", "song.mp3"), "audio-bytes")
	mustWrite(t, filepath.Join(root, "video", "notes.txt"), "text")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/files/play?path=video/clip.mp4")
	if err != nil {
		t.Fatalf("GET play: %v", err)
	}
	body := readAll(t, resp)
	_ = resp.Body.Close()
	// html/template escapes the "/" in the query value as %2f, which the server decodes
	// back; assert on the decoded path so the check does not depend on that escaping.
	if !strings.Contains(body, "<video") || !strings.Contains(body, "/files/raw?path=video") {
		t.Errorf("video page missing <video> or raw source:\n%s", body)
	}

	resp2, err := http.Get(ts.URL + "/files/play?path=video/song.mp3")
	if err != nil {
		t.Fatalf("GET play audio: %v", err)
	}
	body2 := readAll(t, resp2)
	_ = resp2.Body.Close()
	if !strings.Contains(body2, "<audio") {
		t.Errorf("audio page missing <audio>:\n%s", body2)
	}

	// A plain text file must not render a player.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp3, err := client.Get(ts.URL + "/files/play?path=video/notes.txt")
	if err != nil {
		t.Fatalf("GET play txt: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusSeeOther {
		t.Errorf("non-media status = %d, want 303 redirect", resp3.StatusCode)
	}
}

// TestOrganizeFileRenameAndMove is the core of the organise feature: "<stars>星-<tag>-<name>"
// plus the original extension, moved into the organize root.
func TestOrganizeFileRenameAndMove(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(root, "video"))
	src := filepath.Join(root, "video", "-1001863711228_48_6138715775020678104.mp4")
	mustWrite(t, src, "video-bytes")

	res, err := OrganizeFile(root, organizeRoot, "", organizeRequest{
		SourceRel: "video/-1001863711228_48_6138715775020678104.mp4",
		Stars:     4,
		Tag:       "抄底",
		Name:      "美女逛超市",
	})
	if err != nil {
		t.Fatalf("OrganizeFile: %v", err)
	}

	want := "4星-抄底-美女逛超市.mp4"
	if res.Name != want {
		t.Errorf("name = %q, want %q", res.Name, want)
	}
	if res.RelPath != want {
		t.Errorf("rel = %q, want %q", res.RelPath, want)
	}
	if _, err := os.Stat(filepath.Join(organizeRoot, want)); err != nil {
		t.Errorf("target file missing: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("source file should be gone after the move, stat err = %v", err)
	}
}

// TestOrganizeFileAvoidsCollision checks that an existing target is never overwritten.
func TestOrganizeFileAvoidsCollision(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "a.mp4"), "first")
	mustWrite(t, filepath.Join(root, "video", "b.mp4"), "second")

	req := organizeRequest{Stars: 5, Tag: "t", Name: "same"}
	if _, err := OrganizeFile(root, organizeRoot, "", organizeRequest{SourceRel: "video/a.mp4", Stars: req.Stars, Tag: req.Tag, Name: req.Name}); err != nil {
		t.Fatalf("first OrganizeFile: %v", err)
	}
	res, err := OrganizeFile(root, organizeRoot, "", organizeRequest{SourceRel: "video/b.mp4", Stars: req.Stars, Tag: req.Tag, Name: req.Name})
	if err != nil {
		t.Fatalf("second OrganizeFile: %v", err)
	}
	if res.Name != "5星-t-same (1).mp4" {
		t.Errorf("second name = %q, want 5星-t-same (1).mp4", res.Name)
	}
	// Both files must still exist with their own content.
	first, _ := os.ReadFile(filepath.Join(organizeRoot, "5星-t-same.mp4"))
	second, _ := os.ReadFile(filepath.Join(organizeRoot, "5星-t-same (1).mp4"))
	if string(first) != "first" || string(second) != "second" {
		t.Errorf("collision handling damaged the files: %q / %q", first, second)
	}
}

// TestOrganizeFileRejectsBadInput covers validation: rating bounds, empty fields, path
// traversal in the source and in the rendered name.
func TestOrganizeFileRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "a.mp4"), "x")
	mustWrite(t, filepath.Join(dir, "secret.txt"), "top secret")

	cases := []struct {
		name string
		req  organizeRequest
	}{
		{"stars too low", organizeRequest{SourceRel: "video/a.mp4", Stars: 0, Tag: "t", Name: "n"}},
		{"stars too high", organizeRequest{SourceRel: "video/a.mp4", Stars: 6, Tag: "t", Name: "n"}},
		{"empty tag", organizeRequest{SourceRel: "video/a.mp4", Stars: 4, Tag: "  ", Name: "n"}},
		{"empty name", organizeRequest{SourceRel: "video/a.mp4", Stars: 4, Tag: "t", Name: ""}},
		{"traversal source", organizeRequest{SourceRel: "../secret.txt", Stars: 4, Tag: "t", Name: "n"}},
		{"absolute source", organizeRequest{SourceRel: "/etc/passwd", Stars: 4, Tag: "t", Name: "n"}},
	}
	for _, c := range cases {
		if _, err := OrganizeFile(root, organizeRoot, "", c.req); err == nil {
			t.Errorf("%s: expected an error, got nil", c.name)
		}
	}

	// A name containing a separator must not create a directory level or escape.
	res, err := OrganizeFile(root, organizeRoot, "", organizeRequest{
		SourceRel: "video/a.mp4", Stars: 4, Tag: "t/../../x", Name: "n/../../y",
	})
	if err != nil {
		t.Fatalf("separator in tag/name: %v", err)
	}
	if strings.ContainsAny(res.Name, `/\`) {
		t.Errorf("sanitised name still contains a separator: %q", res.Name)
	}
	abs, _ := filepath.Abs(res.AbsPath)
	if !strings.HasPrefix(abs, organizeRoot) {
		t.Errorf("file escaped the organize root: %s", abs)
	}
}

// TestOrganizeFileCustomTemplate checks the [organize] template override and that the
// extension is appended only once.
func TestOrganizeFileCustomTemplate(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "a.mp4"), "x")

	res, err := OrganizeFile(root, organizeRoot, "{{ .Stars }}star-{{ .Tag }}-{{ .Name }}", organizeRequest{
		SourceRel: "video/a.mp4", Stars: 3, Tag: "tag", Name: "title",
	})
	if err != nil {
		t.Fatalf("OrganizeFile: %v", err)
	}
	if res.Name != "3star-tag-title.mp4" {
		t.Errorf("name = %q", res.Name)
	}

	// A template that already includes the extension must not double it.
	mustWrite(t, filepath.Join(root, "video", "b.mp4"), "y")
	res2, err := OrganizeFile(root, organizeRoot, "{{ .Name }}.mp4", organizeRequest{
		SourceRel: "video/b.mp4", Stars: 1, Tag: "t", Name: "named",
	})
	if err != nil {
		t.Fatalf("OrganizeFile ext template: %v", err)
	}
	if res2.Name != "named.mp4" {
		t.Errorf("name = %q, want named.mp4", res2.Name)
	}
}

// TestDefaultOrganizeHelpers pins the prefilled values of the form.
func TestDefaultOrganizeHelpers(t *testing.T) {
	cases := []struct {
		file string
		want string
	}{
		{"-1001863711228_48_6138715775020678104_美女逛超市.mp4", "美女逛超市"},
		{"-1001863711228_48_6138715775020678104.mp4", "未命名"},
		{"-1002265462358_13391_(1).mp4", "未命名"},
		{"plain name.mp4", "plain name"},
		{"dup (2).mp4", "dup"},
		{"", ""},
	}
	for _, c := range cases {
		got := defaultOrganizeName(c.file)
		if c.want == "" {
			// the fallback keeps the original stem instead of returning an empty name
			if got == "" {
				t.Errorf("defaultOrganizeName(%q) returned an empty string", c.file)
			}
			continue
		}
		if got != c.want {
			t.Errorf("defaultOrganizeName(%q) = %q, want %q", c.file, got, c.want)
		}
	}
	if got := defaultOrganizeTag("video/a.mp4"); got != "video" {
		t.Errorf("defaultOrganizeTag = %q, want video", got)
	}
	if got := defaultOrganizeTag("a.mp4"); got != "未分类" {
		t.Errorf("defaultOrganizeTag at root = %q, want 未分类", got)
	}
}

// TestOrganizeEndToEnd drives the whole HTTP flow: form -> POST -> file moved.
func TestOrganizeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "-1001863711228_48_6138715775020678104.mp4"), "video-bytes")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{
		ConfigPath:   cfgPath,
		OrganizeRoot: organizeRoot,
		Logger:       zap.NewNop(),
	})

	// The form is prefilled from the file name and its folder.
	resp, err := http.Get(ts.URL + "/files/organize?path=video/-1001863711228_48_6138715775020678104.mp4")
	if err != nil {
		t.Fatalf("GET organize: %v", err)
	}
	form := readAll(t, resp)
	_ = resp.Body.Close()
	if !strings.Contains(form, `value="video"`) {
		t.Errorf("tag not prefilled from the folder:\n%s", form)
	}
	if !strings.Contains(form, `value="4"`) {
		t.Errorf("stars not prefilled:\n%s", form)
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	post := url.Values{
		"path":  {"video/-1001863711228_48_6138715775020678104.mp4"},
		"stars": {"4"},
		"tag":   {"抄底"},
		"name":  {"美女逛超市"},
	}
	resp2, err := client.PostForm(ts.URL+"/files/organize", post)
	if err != nil {
		t.Fatalf("POST organize: %v", err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", resp2.StatusCode)
	}

	moved := filepath.Join(organizeRoot, "4星-抄底-美女逛超市.mp4")
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("organised file missing at %s: %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(root, "video", "-1001863711228_48_6138715775020678104.mp4")); !os.IsNotExist(err) {
		t.Errorf("source file still present after organise")
	}
}

// TestOrganizeRejectsTraversalInForm makes sure a crafted POST cannot move files outside
// the download root.
func TestOrganizeRejectsTraversalInForm(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	organizeRoot := filepath.Join(dir, "organized")
	mustMkdirAll(t, root)
	mustWrite(t, filepath.Join(dir, "secret.txt"), "top secret")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath, OrganizeRoot: organizeRoot})

	post := url.Values{
		"path":  {"../secret.txt"},
		"stars": {"4"},
		"tag":   {"t"},
		"name":  {"n"},
	}
	resp, err := http.PostForm(ts.URL+"/files/organize", post)
	if err != nil {
		t.Fatalf("POST organize: %v", err)
	}
	body := readAll(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusSeeOther {
		t.Fatalf("traversal POST succeeded:\n%s", body)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.txt")); err != nil {
		t.Errorf("secret file disappeared: %v", err)
	}
}

// TestConfigFormOrganizeSection checks that the panel exposes [organize] and that a bad
// template is rejected before the file is touched.
func TestConfigFormOrganizeSection(t *testing.T) {
	dir := t.TempDir()
	cfgPath := testConfig(t, dir, filepath.Join(dir, "downloads"))
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/config")
	if err != nil {
		t.Fatalf("GET /config: %v", err)
	}
	page := readAll(t, resp)
	_ = resp.Body.Close()
	if !strings.Contains(page, "organize.path") || !strings.Contains(page, "organize.template") {
		t.Errorf("config page does not expose the [organize] section")
	}

	base := url.Values{
		"bot_token":                 {"tok-123"},
		"download_path":             {filepath.Join(dir, "downloads")},
		"tags":                      {"video"},
		"telegram.identity":         {"tdesktop"},
		"telegram.session":          {"data/session.json"},
		"bot.max_concurrency":       {"3"},
		"download.threads":          {"4"},
		"download.file_concurrency": {"2"},
		"download.template":         {"{{ .FileName }}"},
	}

	// A broken template must be rejected by validation.
	bad := url.Values{}
	for k, v := range base {
		bad[k] = v
	}
	bad.Set("organize.path", "./organized")
	bad.Set("organize.template", "{{ .Stars }星")
	resp2, err := http.PostForm(ts.URL+"/config", bad)
	if err != nil {
		t.Fatalf("POST /config (bad template): %v", err)
	}
	body2 := readAll(t, resp2)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(body2, "organize.template") {
		t.Errorf("bad template was not rejected: status=%d", resp2.StatusCode)
	}

	// A valid one is written into the file.
	good := url.Values{}
	for k, v := range base {
		good[k] = v
	}
	good.Set("organize.path", "/data/organized")
	good.Set("organize.template", "{{ .Stars }}星-{{ .Tag }}-{{ .Name }}")

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp3, err := client.PostForm(ts.URL+"/config", good)
	if err != nil {
		t.Fatalf("POST /config: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", resp3.StatusCode)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "[organize]") || !strings.Contains(text, "/data/organized") {
		t.Errorf("[organize] not written:\n%s", text)
	}
	if !strings.Contains(text, "# keep me") {
		t.Errorf("comments dropped by the config save:\n%s", text)
	}
}

// TestFilesWorkspaceMarkup pins the pieces the browser script relies on: the workspace
// container, the search/sort controls, the rating radios and the data attributes that feed
// the organise form. Losing one of them silently breaks the page, so they are asserted.
func TestFilesWorkspaceMarkup(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "downloads")
	mustMkdirAll(t, filepath.Join(root, "video"))
	mustWrite(t, filepath.Join(root, "video", "-1001863711228_48_6138715775020678104_美女逛超市.mp4"), "x")

	cfgPath := testConfig(t, dir, root)
	ts := newTestServer(t, Options{ConfigPath: cfgPath})

	resp, err := http.Get(ts.URL + "/files?path=video")
	if err != nil {
		t.Fatalf("GET /files: %v", err)
	}
	page := readAll(t, resp)
	_ = resp.Body.Close()

	for _, want := range []string{
		`id="workspace"`,
		`id="filter"`, `id="sort"`, `id="items"`,
		`id="player"`, `id="audioplayer"`,
		`id="organize-form"`, `id="org-tag"`, `id="org-name"`, `id="org-preview"`,
		`id="rate"`, `id="loop"`, `id="fs"`,
		`name="stars" id="org-star4" value="4" checked`,
		`data-kind="video"`,
		`data-name="美女逛超市"`,
		`data-tag="video"`,
		`data-ext=".mp4"`,
		`data-template=`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("workspace page is missing %q", want)
		}
	}

	// The standalone organise page must keep working without JavaScript: radios, not a
	// script-only widget.
	resp2, err := http.Get(ts.URL + "/files/organize?path=video/-1001863711228_48_6138715775020678104_美女逛超市.mp4")
	if err != nil {
		t.Fatalf("GET organize: %v", err)
	}
	form := readAll(t, resp2)
	_ = resp2.Body.Close()
	for _, want := range []string{`name="stars" id="star4" value="4" checked`, `data-ext=".mp4"`, `id="org-preview"`} {
		if !strings.Contains(form, want) {
			t.Errorf("organize page is missing %q", want)
		}
	}
}
