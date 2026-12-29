package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

const (
	defaultLogLines = 150
	maxLogLines     = 1000
	maxLogReadBytes = 512 * 1024 // cap tail read at 512 KiB
)

type logEntry struct {
	Time   string `json:"time"`
	Level  string `json:"level"`
	Caller string `json:"caller,omitempty"`
	Msg    string `json:"msg"`
	Fields string `json:"fields,omitempty"`
	Raw    string `json:"raw"`
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := defaultLogLines
	if raw := strings.TrimSpace(r.URL.Query().Get("lines")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > maxLogLines {
				n = maxLogLines
			}
			limit = n
		}
	}
	levelFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("level")))
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	logPath := s.opts.LogPath
	if logPath == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"exists":  false,
			"path":    "",
			"entries": []logEntry{},
		})
		return
	}

	rawLines, exists, err := readTailLines(logPath, maxLogReadBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取日志失败: "+err.Error())
		return
	}
	if !exists {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"exists":  false,
			"path":    logPath,
			"entries": []logEntry{},
		})
		return
	}

	entries := make([]logEntry, 0, min(len(rawLines), limit))
	for _, line := range rawLines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		e := parseLogLine(line)
		if levelFilter != "" && levelFilter != "ALL" && e.Level != levelFilter {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.Raw), query) {
			continue
		}
		entries = append(entries, e)
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}

	// Return newest first for convenient reading in the dashboard.
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"exists":  true,
		"path":    logPath,
		"entries": entries,
	})
}

func readTailLines(path string, maxBytes int64) ([]string, bool, error) {
	f, err := os.Open(path) // #nosec G304 -- path is the configured data/tgshelf.log file
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	size := fi.Size()
	start := int64(0)
	truncated := false
	if size > maxBytes {
		start = size - maxBytes
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, false, err
	}
	if truncated {
		// Drop the potentially partial first line after seeking into the middle of a file.
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	return strings.Split(string(data), "\n"), true, nil
}

func parseLogLine(line string) logEntry {
	e := logEntry{
		Level: "INFO",
		Msg:   line,
		Raw:   line,
	}
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return e
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return e
	}
	if v, ok := m["ts"].(string); ok {
		e.Time = v
		delete(m, "ts")
	}
	if v, ok := m["level"].(string); ok {
		e.Level = strings.ToUpper(v)
		delete(m, "level")
	}
	if v, ok := m["caller"].(string); ok {
		e.Caller = v
		delete(m, "caller")
	}
	if v, ok := m["msg"].(string); ok {
		e.Msg = v
		delete(m, "msg")
	}
	if len(m) > 0 {
		if b, err := json.Marshal(m); err == nil {
			e.Fields = string(b)
		}
	}
	return e
}
