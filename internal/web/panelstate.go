package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	internfs "github.com/1368129224/tgshelf/internal/fs"
)

// DefaultStateFile is the panel's bookkeeping file. It lives next to the config so the
// same volume mount persists both.
const DefaultStateFile = "panel_state.json"

// stateVersion is the schema version written into the state file.
const stateVersion = 1

// FileState is what the panel remembers about one file of the download root: the rating
// the user gave it and whether it has been played.
type FileState struct {
	Stars     int   `json:"stars,omitempty"`      // 1-5, 0 when unrated
	Watched   bool  `json:"watched,omitempty"`    // true once the file has been played
	WatchedAt int64 `json:"watched_at,omitempty"` // unix seconds of the last change
	RatedAt   int64 `json:"rated_at,omitempty"`   // unix seconds of the last rating
}

// empty reports whether the entry carries no information, so it can be dropped. The
// timestamps alone do not keep an entry alive: clearing a flag clears its timestamp too.
func (f FileState) empty() bool {
	return f.Stars == 0 && !f.Watched
}

// stateFile is the on-disk shape of the state store.
type stateFile struct {
	Version int                   `json:"version"`
	Files   map[string]*FileState `json:"files"`
}

// stateStore persists ratings and the "watched" flag of the download root's files.
//
// Every mutation re-reads the file before writing it back, so two panel processes that
// share one config directory (the production container and the debug one) do not clobber
// each other's entries.
type stateStore struct {
	path string
	mu   sync.Mutex
}

func newStateStore(path string) *stateStore { return &stateStore{path: path} }

// stateKey normalises a relative path into the map key used by the store. Anything that
// could leave the download root (absolute paths, "..", NUL) maps to "" and is refused.
func stateKey(rel string) string {
	clean := strings.Trim(strings.TrimSpace(filepath.ToSlash(rel)), "/")
	if clean == "" || clean == "." || strings.ContainsRune(clean, 0) || filepath.IsAbs(clean) {
		return ""
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	return clean
}

// read loads the state file. A missing or empty file yields an empty state.
func (s *stateStore) read() (*stateFile, error) {
	sf := &stateFile{Version: stateVersion, Files: map[string]*FileState{}}
	data, err := os.ReadFile(s.path) // #nosec G304 -- s.path comes from Options, never from a request
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return sf, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return sf, nil
	}
	var onDisk stateFile
	if err := json.Unmarshal(data, &onDisk); err != nil {
		return nil, fmt.Errorf("web: parse %s: %w", s.path, err)
	}
	if onDisk.Files == nil {
		onDisk.Files = map[string]*FileState{}
	}
	onDisk.Version = stateVersion
	return &onDisk, nil
}

// write persists the state atomically.
func (s *stateStore) write(sf *stateFile) error {
	data, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	return internfs.AtomicWriteFile(s.path, append(data, '\n'), 0o600)
}

// All returns a copy of every known entry, keyed by the relative path of the file.
func (s *stateStore) All() map[string]FileState {
	s.mu.Lock()
	defer s.mu.Unlock()

	sf, err := s.read()
	if err != nil {
		return map[string]FileState{}
	}
	out := make(map[string]FileState, len(sf.Files))
	for k, v := range sf.Files {
		if v != nil {
			out[k] = *v
		}
	}
	return out
}

// Get returns the state of one file; a missing entry yields the zero value.
func (s *stateStore) Get(rel string) FileState {
	key := stateKey(rel)
	if key == "" {
		return FileState{}
	}
	return s.All()[key]
}

// update applies fn to the on-disk state and writes it back, dropping entries that end up
// empty.
func (s *stateStore) update(fn func(files map[string]*FileState)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sf, err := s.read()
	if err != nil {
		return err
	}
	fn(sf.Files)
	for k, v := range sf.Files {
		if v == nil || v.empty() {
			delete(sf.Files, k)
		}
	}
	return s.write(sf)
}

// SetStars stores a rating. stars outside [MinStars, MaxStars] clears the rating.
func (s *stateStore) SetStars(rel string, stars int) error {
	key := stateKey(rel)
	if key == "" {
		return errors.New("web: invalid file path")
	}
	now := time.Now().Unix()
	return s.update(func(files map[string]*FileState) {
		entry := files[key]
		if entry == nil {
			entry = &FileState{}
			files[key] = entry
		}
		entry.Stars = stars
		entry.RatedAt = 0
		if stars > 0 {
			entry.RatedAt = now
		}
	})
}

// SetWatched marks a file as played (or not).
func (s *stateStore) SetWatched(rel string, watched bool) error {
	key := stateKey(rel)
	if key == "" {
		return errors.New("web: invalid file path")
	}
	now := time.Now().Unix()
	return s.update(func(files map[string]*FileState) {
		entry := files[key]
		if entry == nil {
			entry = &FileState{}
			files[key] = entry
		}
		entry.Watched = watched
		entry.WatchedAt = 0
		if watched {
			entry.WatchedAt = now
		}
	})
}

// Forget drops the entry of a file that left the download root (organised or deleted).
func (s *stateStore) Forget(rel string) error {
	key := stateKey(rel)
	if key == "" {
		return nil
	}
	return s.update(func(files map[string]*FileState) {
		delete(files, key)
	})
}
