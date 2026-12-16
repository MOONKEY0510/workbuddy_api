package panel

import (
	"encoding/json"
	"io"
	"net/http"
)

func (p *Panel) groupsList(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": p.cfg.Pool.Groups()})
}

func (p *Panel) groupCreate(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	var body struct {
		Name          string   `json:"name"`
		Note          string   `json:"note"`
		BlockedModels []string `json:"blocked_models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	group, err := p.cfg.Pool.CreateGroup(body.Name, body.Note, body.BlockedModels)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": group})
}

func (p *Panel) groupUpdate(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	var body struct {
		Name          string   `json:"name"`
		Note          string   `json:"note"`
		BlockedModels []string `json:"blocked_models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	group, err := p.cfg.Pool.UpdateGroup(r.PathValue("id"), body.Name, body.Note, body.BlockedModels)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "group": group})
}

func (p *Panel) groupDelete(w http.ResponseWriter, r *http.Request) {
	if p.cfg.Pool == nil {
		writeErr(w, http.StatusNotImplemented, "account pool not available")
		return
	}
	if !p.cfg.Pool.DeleteGroup(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "group not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
