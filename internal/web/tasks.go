package web

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/1368129224/tgshelf/internal/bot"
	"github.com/1368129224/tgshelf/internal/state"
)

type taskView struct {
	ID          string            `json:"id"`
	ChatID      int64             `json:"chat_id"`
	Link        string            `json:"link"`
	Tag         string            `json:"tag"`
	State       state.TaskState   `json:"state"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   *time.Time        `json:"started_at,omitempty"`
	FinishedAt  *time.Time        `json:"finished_at,omitempty"`
	DurationSec float64           `json:"duration_sec"`
	Error       string            `json:"error,omitempty"`
	Live        *bot.LiveProgress `json:"live,omitempty"`
	CanCancel   bool              `json:"can_cancel"`
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	tasks, _, err := s.readTasksAndEntities()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取任务失败: "+err.Error())
		return
	}

	var live map[string]bot.LiveProgress
	if s.opts.Controller != nil {
		live = s.opts.Controller.LiveProgressSnapshot()
	}

	stateFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("state")))
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	allViews := buildTaskViews(tasks, live)
	canControl := s.opts.Controller != nil
	filtered := make([]taskView, 0, len(allViews))
	for _, tv := range allViews {
		if canControl && (tv.State == state.StateRunning || tv.State == state.StatePending) {
			tv.CanCancel = true
		}
		if stateFilter != "" && stateFilter != "ALL" {
			if stateFilter == "ACTIVE" {
				if tv.State != state.StateRunning && tv.State != state.StatePending {
					continue
				}
			} else if string(tv.State) != stateFilter {
				continue
			}
		}
		if query != "" {
			hay := strings.ToLower(tv.ID + " " + tv.Link + " " + tv.Tag + " " + tv.Error)
			if !strings.Contains(hay, query) {
				continue
			}
		}
		filtered = append(filtered, tv)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"can_control": canControl,
		"can_purge":   s.opts.Store != nil,
		"summary":     summarizeTasks(tasks),
		"tasks":       filtered,
	})
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if s.opts.Controller == nil {
		writeError(w, http.StatusConflict, "当前为独立面板模式（-web-only），无法取消运行中的 Bot 任务")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "缺少任务 ID")
		return
	}
	if err := s.opts.Controller.CancelTask(r.Context(), id); err != nil {
		if errors.Is(err, bot.ErrTaskTerminal) {
			writeError(w, http.StatusConflict, "任务已结束，无法取消")
			return
		}
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"task_id": id,
	})
}

func (s *Server) handlePurgeTasks(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		writeError(w, http.StatusConflict, "当前为只读状态快照模式，无法清理任务记录")
		return
	}
	olderThan := time.Duration(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("hours")); raw != "" {
		h, err := strconv.Atoi(raw)
		if err != nil || h < 0 {
			writeError(w, http.StatusBadRequest, "无效的 hours 参数")
			return
		}
		olderThan = time.Duration(h) * time.Hour
	}
	purged := s.opts.Store.PurgeTerminal(olderThan)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"purged": purged,
	})
}

func buildTaskViews(tasks []state.Task, live map[string]bot.LiveProgress) []taskView {
	now := time.Now()
	views := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		tv := taskView{
			ID:         t.ID,
			ChatID:     t.ChatID,
			Link:       t.Link,
			Tag:        t.Tag,
			State:      t.State,
			CreatedAt:  t.CreatedAt,
			StartedAt:  t.StartedAt,
			FinishedAt: t.FinishedAt,
			Error:      t.Error,
		}
		if t.StartedAt != nil {
			end := now
			if t.FinishedAt != nil {
				end = *t.FinishedAt
			}
			if d := end.Sub(*t.StartedAt); d > 0 {
				tv.DurationSec = d.Seconds()
			}
		}
		if live != nil {
			if lp, ok := live[t.ID]; ok {
				cp := lp
				tv.Live = &cp
			}
		}
		views = append(views, tv)
	}

	sort.SliceStable(views, func(i, j int) bool {
		ri := stateRank(views[i].State)
		rj := stateRank(views[j].State)
		if ri != rj {
			return ri < rj
		}
		return views[i].CreatedAt.After(views[j].CreatedAt)
	})
	return views
}

func stateRank(st state.TaskState) int {
	switch st {
	case state.StateRunning:
		return 0
	case state.StatePending:
		return 1
	default:
		return 2
	}
}
