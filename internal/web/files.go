// Package web serves the built-in management panel: a config editor and a browser for
// the download directory.
//
// It uses nothing but the standard library (net/http with Go 1.22 method+path patterns,
// html/template with embedded templates), so the panel adds no dependency to the module
// and no build step to the deployment.
package web

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/1368129224/tgshelf/internal/naming"
)

// Entry is one row of the download browser.
type Entry struct {
	Name    string
	RelPath string // relative to the download root, "/" separated
	IsDir   bool
	Size    int64
	ModTime time.Time
	Media   string // "video" / "audio" when the file can be played in the browser
	Stars   int    // rating saved by the panel, 0 when unrated
	Watched bool   // true once the file has been played
}

// Crumb is one step of the breadcrumb navigation.
type Crumb struct {
	Name    string
	RelPath string
}

// Listing is the rendered state of one directory below the download root.
type Listing struct {
	Root      string // absolute download root
	RelPath   string // current directory, "/" separated, "" for the root
	ParentRel string // parent directory, "" when already at the root
	Parts     []Crumb
	Entries   []Entry
	Files     int   // number of regular files in this directory (not recursive)
	TotalSize int64 // total size of those files
}

// ListDir reads the directory rel (relative to root) and returns a sorted listing.
//
// rel is untrusted input (it comes from the query string), so it goes through
// naming.SafeJoin: any traversal, absolute path, NUL byte or symlink escape is rejected
// before a single byte is read.
func ListDir(root, rel string) (*Listing, error) {
	clean := strings.Trim(strings.TrimSpace(filepath.ToSlash(rel)), "/")
	if clean == "." {
		clean = ""
	}

	// Check the root itself first: naming.SafeJoin's ancestor check cannot tell "the root
	// does not exist yet" from a symlink escape when the root is missing, so a fresh
	// deployment would report a confusing error instead of "nothing downloaded yet".
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}

	dir, err := naming.SafeJoin(root, clean)
	if err != nil {
		return nil, err
	}

	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve download root %q: %w", root, err)
	}

	l := &Listing{Root: rootAbs, RelPath: clean}

	// Breadcrumbs: "video/sub" -> [video, video/sub], parent -> "video".
	if clean != "" {
		parts := strings.Split(clean, "/")
		acc := ""
		for i, part := range parts {
			acc = path1(acc, part)
			l.Parts = append(l.Parts, Crumb{Name: part, RelPath: acc})
			if i == len(parts)-2 {
				l.ParentRel = acc
			}
		}
	}

	f, err := os.Open(dir) // #nosec G304 G703 -- dir comes from naming.SafeJoin, which confines it to root
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	items, err := f.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, err)
	}

	for _, it := range items {
		name := it.Name()
		info, ierr := it.Info()
		if ierr != nil {
			continue // the file vanished between ReadDir and Info
		}
		e := Entry{
			Name:    name,
			RelPath: path1(clean, name),
			IsDir:   info.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		}
		if !e.IsDir {
			e.Media = MediaKind(name)
			l.Files++
			l.TotalSize += e.Size
		}
		l.Entries = append(l.Entries, e)
	}

	// Directories first, then files, both by name (case-insensitive so "Video" and
	// "video" do not end up far apart).
	sort.SliceStable(l.Entries, func(i, j int) bool {
		a, b := l.Entries[i], l.Entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})

	return l, nil
}

// path1 joins a relative directory and a name with a forward slash, treating "" as the
// root so the result never starts with a slash.
func path1(dir, name string) string {
	switch {
	case dir == "":
		return name
	case name == "":
		return dir
	default:
		return dir + "/" + name
	}
}

// errNotDir is returned when a download request points at a directory instead of a file.
var errNotDir = errors.New("web: not a regular file")

// OpenDownload resolves rel inside root and opens it for serving.
// The caller must close the returned file. Directory targets and symlink escapes are
// rejected, so the download endpoint can never hand out anything outside the download
// root.
func OpenDownload(root, rel string) (*os.File, os.FileInfo, error) {
	clean := strings.Trim(strings.TrimSpace(filepath.ToSlash(rel)), "/")
	if clean == "" {
		return nil, nil, errNotDir
	}
	abs, err := naming.SafeJoin(root, clean)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Lstat(abs) // #nosec G703 -- abs comes from naming.SafeJoin, confined to root
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errNotDir
	}
	f, err := os.Open(abs) // #nosec G304 G703 -- abs comes from naming.SafeJoin, confined to root
	if err != nil {
		return nil, nil, err
	}
	return f, info, nil
}
