package panel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
)

func (p *Panel) accountSettings(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	uid := r.PathValue("uid")
	var body struct {
		Paused        bool     `json:"paused"`
		Priority      int      `json:"priority"`
		Groups        []string `json:"groups"`
		BlockedModels []string `json:"blocked_models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if body.Priority < 0 || body.Priority > pool.MaxPriority {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("priority must be 0-%d", pool.MaxPriority))
		return
	}
	if _, ok := p.cfg.Pool.Status(uid); !ok {
		writeErr(w, http.StatusNotFound, "account not found")
		return
	}
	if err := p.cfg.Pool.SetAccountGroups(uid, body.Groups); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	p.cfg.Pool.SetPriority(uid, body.Priority)
	p.cfg.Pool.SetPaused(uid, body.Paused)
	p.cfg.Pool.SetBlockedModels(uid, body.BlockedModels)
	status, _ := p.cfg.Pool.Status(uid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "account": status})
}

func (p *Panel) accountsBatch(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	var body struct {
		Action   string   `json:"action"`
		UIDs     []string `json:"uids"`
		Priority int      `json:"priority"`
		GroupID  string   `json:"group_id"`
		Models   []string `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if len(body.UIDs) == 0 {
		writeErr(w, http.StatusBadRequest, "uids is required")
		return
	}
	results := make(map[string]string, len(body.UIDs))
	okCount, failed := 0, 0
	for _, uid := range body.UIDs {
		if err := p.applyAccountAction(uid, body.Action, body.Priority, body.GroupID, body.Models); err != nil {
			results[uid] = err.Error()
			failed++
		} else {
			results[uid] = "ok"
			okCount++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": failed == 0, "results": results, "success": okCount, "failed": failed})
}

func (p *Panel) applyAccountAction(uid, action string, priority int, groupID string, models []string) error {
	status, ok := p.cfg.Pool.Status(uid)
	if !ok {
		return fmt.Errorf("account not found")
	}
	switch action {
	case "pause":
		if !p.cfg.Pool.SetPaused(uid, true) {
			return fmt.Errorf("account not found")
		}
	case "resume":
		if !p.cfg.Pool.SetPaused(uid, false) {
			return fmt.Errorf("account not found")
		}
	case "disable":
		p.cfg.Pool.Disable(uid, "disabled from panel")
	case "revive":
		p.cfg.Pool.Revive(uid)
	case "priority":
		if priority < 0 || priority > pool.MaxPriority {
			return fmt.Errorf("priority must be 0-%d", pool.MaxPriority)
		}
		p.cfg.Pool.SetPriority(uid, priority)
	case "join_group":
		if !p.cfg.Pool.GroupExists(groupID) {
			return fmt.Errorf("group not found")
		}
		groups := append([]string{}, status.Groups...)
		if !slices.Contains(groups, groupID) {
			groups = append(groups, groupID)
		}
		return p.cfg.Pool.SetAccountGroups(uid, groups)
	case "leave_group":
		groups := slices.DeleteFunc(append([]string{}, status.Groups...), func(id string) bool { return id == groupID })
		return p.cfg.Pool.SetAccountGroups(uid, groups)
	case "block_models":
		if !p.cfg.Pool.AddBlockedModels(uid, models) {
			return fmt.Errorf("account not found")
		}
	case "unblock_models":
		if !p.cfg.Pool.RemoveBlockedModels(uid, models) {
			return fmt.Errorf("account not found")
		}
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
	return nil
}
