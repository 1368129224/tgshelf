package web

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/1368129224/tgshelf/internal/naming"
)

// DefaultOrganizeTemplate is the file name rule used when the config has no
// [organize] template: "<stars>星-<tag>-<name>".
const DefaultOrganizeTemplate = "{{ .Stars }}星-{{ .Tag }}-{{ .Name }}"

// DefaultOrganizePath is the organize root used when the config has no [organize] path.
const DefaultOrganizePath = "./organized"

// MinStars / MaxStars bound the rating that goes into the file name.
const (
	MinStars = 1
	MaxStars = 5
)

// organizeRequest is one "rename + move" submission from the browser.
type organizeRequest struct {
	SourceRel string // relative to the download root
	Stars     int
	Tag       string
	Name      string
	TargetDir string // optional absolute destination directory; empty means organizeRoot
}

// organizeResult is where the file ended up.
type organizeResult struct {
	AbsPath string // absolute path on disk
	RelPath string // relative to the organize root, "/" separated
	Name    string // file name
}

// organizeTemplateData is the context handed to the [organize] template.
type organizeTemplateData struct {
	Stars int
	Tag   string
	Name  string
}

// OrganizeFile moves one file out of the download root into the organize root,
// renaming it according to tpl (default: "<stars>星-<tag>-<name>").
//
// Safety:
//   - the source path goes through naming.SafeJoin, so a crafted ?path= cannot reach
//     anything outside the download root;
//   - the rendered name goes through naming.Sanitize, so a tag or title containing "/"
//     or ".." cannot escape the organize root;
//   - an existing target is never overwritten: "name (1).ext" is used instead;
//   - the move falls back to copy+remove when rename fails across filesystems.
func OrganizeFile(downloadRoot, organizeRoot, tpl string, req organizeRequest) (organizeResult, error) {
	var zero organizeResult

	if req.Stars < MinStars || req.Stars > MaxStars {
		return zero, fmt.Errorf("星级必须在 %d-%d 之间，收到 %d", MinStars, MaxStars, req.Stars)
	}

	tag := naming.Sanitize(strings.TrimSpace(req.Tag))
	name := naming.Sanitize(strings.TrimSpace(req.Name))
	if strings.TrimSpace(req.Tag) == "" {
		return zero, errors.New("tag 不能为空")
	}
	if strings.TrimSpace(req.Name) == "" {
		return zero, errors.New("名字不能为空")
	}

	src, err := naming.SafeJoin(downloadRoot, strings.Trim(strings.TrimSpace(filepath.ToSlash(req.SourceRel)), "/"))
	if err != nil {
		return zero, err
	}
	info, err := os.Lstat(src) // #nosec G703 -- src comes from naming.SafeJoin, confined to the download root
	if err != nil {
		return zero, err
	}
	if !info.Mode().IsRegular() {
		return zero, errors.New("只能整理普通文件")
	}

	base, err := renderOrganizeName(tpl, organizeTemplateData{Stars: req.Stars, Tag: tag, Name: name})
	if err != nil {
		return zero, err
	}
	// The template output is sanitised again: a template such as "{{ .Name }}/x" must not
	// be able to create a directory level or leave the organize root.
	base = naming.Sanitize(base)
	if base == "" || base == "_" {
		return zero, errors.New("整理后的文件名为空")
	}

	ext := filepath.Ext(src)
	if ext != "" && !strings.EqualFold(filepath.Ext(base), ext) {
		base += ext
	}

	dstDir := organizeRoot
	if sub := strings.Trim(strings.TrimSpace(req.TargetDir), "/"); sub != "" {
		var err error
		dstDir, err = naming.SafeJoin(organizeRoot, sub)
		if err != nil {
			return zero, fmt.Errorf("目标子目录不合法: %w", err)
		}
	}
	// 0700/0600 match what the download kernel writes (internal/fs.CreateExclusive), so
	// the organised library keeps the same permissions as the downloads it came from.
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return zero, fmt.Errorf("创建整理目录 %q: %w", dstDir, err)
	}

	dst, err := moveWithUniqueName(src, dstDir, base)
	if err != nil {
		return zero, err
	}

	rel, rerr := filepath.Rel(dstDir, dst)
	if rerr != nil {
		rel = filepath.Base(dst)
	}
	return organizeResult{
		AbsPath: dst,
		RelPath: filepath.ToSlash(rel),
		Name:    filepath.Base(dst),
	}, nil
}

// renderOrganizeName renders the naming template with the given data.
func renderOrganizeName(tpl string, data organizeTemplateData) (string, error) {
	if strings.TrimSpace(tpl) == "" {
		tpl = DefaultOrganizeTemplate
	}
	t, err := template.New("organize").Option("missingkey=error").Parse(tpl)
	if err != nil {
		return "", fmt.Errorf("解析整理模板 %q: %w", tpl, err)
	}
	var sb strings.Builder
	if err := t.Execute(&sb, data); err != nil {
		return "", fmt.Errorf("渲染整理模板 %q: %w", tpl, err)
	}
	return strings.TrimSpace(sb.String()), nil
}

// moveWithUniqueName moves src to dir/name, avoiding collisions by appending " (1)",
// " (2)" ... to the stem. It returns the final path.
func moveWithUniqueName(src, dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)

	for i := 0; i < 1000; i++ {
		candidate := stem + ext
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		dst := filepath.Join(dir, candidate)
		if _, err := os.Lstat(dst); err == nil {
			continue // taken, try the next suffix
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := moveFile(src, dst); err != nil {
			return "", err
		}
		return dst, nil
	}
	return "", fmt.Errorf("目标目录里同名文件过多: %s", name)
}

// moveFile renames src to dst, falling back to copy+remove when rename fails (typically
// EXDEV: the organize root lives on another filesystem). The copy uses O_EXCL so an
// existing target is never clobbered.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src) // #nosec G304 G703 -- src is a SafeJoin-confined path
	if err != nil {
		return fmt.Errorf("打开源文件: %w", err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- dst is dir+base from naming.Sanitize
	if err != nil {
		return fmt.Errorf("创建目标文件: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("复制文件: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("关闭目标文件: %w", err)
	}
	if err := os.Remove(src); err != nil {
		return fmt.Errorf("删除源文件: %w", err)
	}
	return nil
}

// telegramPrefix matches the "<dialogID>_<messageID>_" prefix the default download
// template puts in front of the original name, plus the "<fileID>_" that Telegram itself
// prepends to document names: "-1001863711228_48_6138715775020678104_美女逛超市.mp4".
var telegramPrefix = regexp.MustCompile(`^-?\d+_\d+_(?:\d+_?)?`)

// dupSuffix matches the collision marker added by naming.UniquePath ("name (1).ext").
// The leading blank is optional: when the original name is empty the download kernel
// produces "-1002265462358_13391_(1).mp4" with no space before the marker.
var dupSuffix = regexp.MustCompile(`\s*\(\d+\)$`)

// defaultOrganizeName derives the prefilled "名字" for the organize form from a file
// name: the extension is dropped, the "<dialogID>_<messageID>_<fileID>_" prefix is
// stripped, and a trailing duplicate marker such as " (1)" is removed.
func defaultOrganizeName(fileName string) string {
	stem := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	base := telegramPrefix.ReplaceAllString(stem, "")
	base = dupSuffix.ReplaceAllString(base, "")
	base = strings.TrimSpace(base)
	if base == "" {
		// Nothing left after stripping the ID prefix and the collision marker: the file
		// has no original name at all (Telegram gives untitled documents none), so ask for
		// one instead of prefilling a meaningless "-1002265462358_13391_(1)".
		return "未命名"
	}
	return base
}

// defaultOrganizeTag derives the prefilled "tag" from the directory the file lives in
// ("video", "music", ...), falling back to "未分类" at the download root.
func defaultOrganizeTag(relPath string) string {
	dir := filepath.ToSlash(filepath.Dir(relPath))
	if dir == "." || dir == "/" || dir == "" {
		return "未分类"
	}
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	return parts[len(parts)-1]
}

// parseStars converts a form value into a rating inside [MinStars, MaxStars].
func parseStars(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, fmt.Errorf("星级不是合法数字: %q", raw)
	}
	if n < MinStars || n > MaxStars {
		return 0, fmt.Errorf("星级必须在 %d-%d 之间", MinStars, MaxStars)
	}
	return n, nil
}
