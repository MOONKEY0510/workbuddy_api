package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/keys"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
)

type keyView struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Note           string      `json:"note,omitempty"`
	Value          string      `json:"value"`
	Enabled        bool        `json:"enabled"`
	Expired        bool        `json:"expired"`
	CreatedAt      string      `json:"created_at"`
	LastUsed       string      `json:"last_used,omitempty"`
	ExpiresAt      string      `json:"expires_at,omitempty"`
	DailyLimit     keys.Limits `json:"daily_limit"`
	TotalLimit     keys.Limits `json:"total_limit"`
	Models         []string    `json:"models,omitempty"`
	Groups         []string    `json:"groups,omitempty"`
	AllowedTargets []string    `json:"allowed_targets,omitempty"`
	DefaultTarget  string      `json:"default_target,omitempty"`
	Used           keys.Usage  `json:"used"`
	Today          keys.Usage  `json:"today"`
	Day            string      `json:"day,omitempty"`
}

func keyViewOf(key keys.Key) keyView {
	view := keyView{
		ID: key.ID, Name: key.Name, Note: key.Note, Value: key.Value,
		Enabled: key.Enabled, Expired: key.Expired(time.Now()),
		CreatedAt:  key.CreatedAt.Format(time.RFC3339),
		DailyLimit: key.DailyLimit, TotalLimit: key.TotalLimit,
		Models: key.Models, Groups: key.Groups,
		AllowedTargets: key.AllowedTargets, DefaultTarget: key.DefaultTarget,
		Used: key.Used, Today: key.Today, Day: key.Day,
	}
	if !key.LastUsed.IsZero() {
		view.LastUsed = key.LastUsed.Format(time.RFC3339)
	}
	if !key.ExpiresAt.IsZero() {
		view.ExpiresAt = key.ExpiresAt.Format(time.RFC3339)
	}
	return view
}

func keyViews(list []keys.Key) []keyView {
	out := make([]keyView, 0, len(list))
	for _, key := range list {
		out = append(out, keyViewOf(key))
	}
	return out
}

func (p *Panel) keysList(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Keys == nil {
		writeErr(w, http.StatusNotImplemented, "key store not available")
		return
	}
	authRequired := p.apiKey() != "" || p.cfg.Keys.Count() > 0
	groups := []pool.GroupView{}
	if p.cfg.Pool != nil {
		groups = p.cfg.Pool.Groups()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"keys":          keyViews(p.cfg.Keys.List()),
		"auth_required": authRequired,
		"groups":        groups,
		"targets":       []string{"workbuddy:cn", "workbuddy:global"},
	})
}

func (p *Panel) keysCreate(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Keys == nil {
		writeErr(w, http.StatusNotImplemented, "key store not available")
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	var input keys.Input
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &input); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
	}
	if !bytes.Contains(raw, []byte(`"enabled"`)) {
		input.Enabled = true
	}
	if err := p.validateKeyGroups(input.Groups); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	key, err := p.cfg.Keys.CreateInput(input)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	log.Printf("panel: 新建 API 密钥 name=%q id=%s", key.Name, key.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": keyViewOf(key)})
}

func (p *Panel) keyUpdate(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Keys == nil {
		writeErr(w, http.StatusNotImplemented, "key store not available")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	id := r.PathValue("id")
	advanced := false
	for _, name := range []string{"note", "expires_at", "daily_limit", "total_limit", "models", "groups", "allowed_targets", "default_target"} {
		if _, ok := fields[name]; ok {
			advanced = true
			break
		}
	}
	var key keys.Key
	if advanced {
		var input keys.Input
		if err := json.Unmarshal(raw, &input); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		if err := p.validateKeyGroups(input.Groups); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		key, err = p.cfg.Keys.UpdateInput(id, input)
		if err != nil {
			if os.IsNotExist(err) {
				writeErr(w, http.StatusNotFound, "key not found")
			} else {
				writeErr(w, http.StatusBadRequest, err.Error())
			}
			return
		}
	} else {
		var body struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
		var ok bool
		key, ok = p.cfg.Keys.Update(id, body.Name, body.Enabled)
		if !ok {
			writeErr(w, http.StatusNotFound, "key not found")
			return
		}
	}
	log.Printf("panel: 更新 API 密钥 id=%s name=%q enabled=%v", key.ID, key.Name, key.Enabled)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": keyViewOf(key)})
}

func (p *Panel) keyRegenerate(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Keys == nil {
		writeErr(w, http.StatusNotImplemented, "key store not available")
		return
	}
	key, err := p.cfg.Keys.Regenerate(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "key not found")
		return
	}
	log.Printf("panel: 重置 API 密钥 id=%s", key.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": keyViewOf(key)})
}

func (p *Panel) keyRemove(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Keys == nil {
		writeErr(w, http.StatusNotImplemented, "key store not available")
		return
	}
	id := r.PathValue("id")
	if !p.cfg.Keys.Remove(id) {
		writeErr(w, http.StatusNotFound, "key not found")
		return
	}
	log.Printf("panel: 删除 API 密钥 id=%s", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *Panel) validateKeyGroups(groups []string) error {
	if len(groups) == 0 {
		return nil
	}
	if p.cfg.Pool == nil {
		return fmt.Errorf("账号分组不可用")
	}
	for _, id := range groups {
		if !p.cfg.Pool.GroupExists(id) {
			return fmt.Errorf("账号分组不存在: %s", id)
		}
	}
	return nil
}
