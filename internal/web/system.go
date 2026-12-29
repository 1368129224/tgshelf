package web

import (
	"fmt"
	"net/http"
	"time"
)

func (s *Server) activeTaskCount() int {
	if s.opts.Store != nil {
		return len(s.opts.Store.ActiveTasks())
	}
	return 0
}

func (s *Server) handleSystemReload(w http.ResponseWriter, r *http.Request) {
	if s.opts.ReloadFunc == nil {
		writeError(w, http.StatusConflict, "当前运行模式不支持热重载")
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if active := s.activeTaskCount(); active > 0 && !force {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":           false,
			"active_tasks": active,
			"error":        fmt.Sprintf("当前有 %d 个正在下载或排队的任务，热重载将中断这些任务", active),
		})
		return
	}
	if err := s.opts.ReloadFunc(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "热重载失败: "+err.Error())
		return
	}
	s.invalidateDirStats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "配置已热重载，Bot 与下载参数已生效",
	})
}

func (s *Server) handleSystemRestart(w http.ResponseWriter, r *http.Request) {
	if s.opts.RestartFunc == nil {
		writeError(w, http.StatusConflict, "当前运行模式不支持通过后台重启服务")
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if active := s.activeTaskCount(); active > 0 && !force {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":           false,
			"active_tasks": active,
			"error":        fmt.Sprintf("当前有 %d 个正在下载或排队的任务，重启服务将中断这些任务", active),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "服务正在优雅重启，预计 3–5 秒后自动恢复",
	})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.opts.RestartFunc()
	}()
}
