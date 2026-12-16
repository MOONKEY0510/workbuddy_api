package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/convert"
	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

const searchPromptPrefix = "Perform a web search for the query:"

type searchMessagesRequest struct {
	Model    string       `json:"model"`
	Stream   bool         `json:"stream"`
	Tools    []searchTool `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

type searchTool struct {
	Type           string   `json:"type"`
	Name           string   `json:"name"`
	AllowedDomains []string `json:"allowed_domains"`
	BlockedDomains []string `json:"blocked_domains"`
}

func (m *searchMessagesRequest) webSearchTool(serverOnly bool) (searchTool, bool) {
	for _, t := range m.Tools {
		if strings.HasPrefix(t.Type, "web_search_") || (!serverOnly && (t.Type == "web_search" || t.Name == "web_search")) {
			return t, true
		}
	}
	return searchTool{}, false
}

func (m *searchMessagesRequest) lastUserText() string {
	for i := len(m.Messages) - 1; i >= 0; i-- {
		if m.Messages[i].Role != "user" {
			continue
		}
		var text string
		if json.Unmarshal(m.Messages[i].Content, &text) == nil {
			return strings.TrimSpace(text)
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Messages[i].Content, &blocks)
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

func stripSearchPrompt(text string) (string, bool) {
	if len(text) < len(searchPromptPrefix) || !strings.EqualFold(text[:len(searchPromptPrefix)], searchPromptPrefix) {
		return text, false
	}
	return strings.TrimSpace(text[len(searchPromptPrefix):]), true
}

func claudeCodeSearch(body []byte) (*searchMessagesRequest, searchTool, string, bool) {
	var req searchMessagesRequest
	if json.Unmarshal(body, &req) != nil {
		return nil, searchTool{}, "", false
	}
	tool, ok := req.webSearchTool(true)
	if !ok {
		return nil, searchTool{}, "", false
	}
	query, ok := stripSearchPrompt(req.lastUserText())
	return &req, tool, query, ok
}

func (h *Handler) searchMessages(w http.ResponseWriter, r *http.Request) {
	body, ok := h.readProtoBody(w, r)
	if !ok {
		return
	}
	var req searchMessagesRequest
	if err := json.Unmarshal(body, &req); err != nil {
		h.writeAnthropicSearchError(w, http.StatusBadRequest, "invalid_request", "request body is not valid JSON: "+err.Error())
		return
	}
	tool, ok := req.webSearchTool(false)
	if !ok {
		h.writeAnthropicSearchError(w, http.StatusBadRequest, "invalid_request",
			"request does not declare the web_search tool; this endpoint only serves web search, not chat (use /v1/messages for chat)")
		return
	}
	query, _ := stripSearchPrompt(req.lastUserText())
	h.anthropicSearch(w, r, &req, tool, query)
}

func (h *Handler) writeAnthropicSearchError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Should-Retry", "false")
	status, body := convert.AnthropicError(convert.ErrorInfo{Status: status, Code: code, Message: msg})
	writeJSON(w, status, body)
}

func (h *Handler) anthropicSearch(w http.ResponseWriter, r *http.Request, req *searchMessagesRequest, tool searchTool, query string) {
	st := newSearchStat(req.Stream)
	defer st.done()
	q := upstream.SearchQuery{
		Query: query, AllowedDomains: tool.AllowedDomains, BlockedDomains: tool.BlockedDomains,
	}
	if err := q.Check(); err != nil {
		h.writeAnthropicSearchError(w, http.StatusBadRequest, "invalid_request", "could not read a search query from the request: "+err.Error())
		st.status = http.StatusBadRequest
		return
	}
	out, f := h.runSearchRequest(r.Context(), r, q, req.Model, st)
	if f != nil {
		h.writeAnthropicSearchError(w, f.status, f.code, f.message())
		st.status = f.status
		return
	}
	st.status = http.StatusOK
	m := newSearchMessage(req.Model, query, out, time.Now())
	if req.Stream {
		m.writeStream(w)
		return
	}
	writeJSON(w, http.StatusOK, m.body())
}

type searchMessage struct {
	id, toolID, model, query, text string
	results                        []searchResultItem
	citations                      []searchCitation
}

type searchResultItem struct {
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type searchCitation struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	CitedText string `json:"cited_text"`
}

func newSearchMessage(model, query string, out *upstream.SearchOutcome, now time.Time) *searchMessage {
	m := &searchMessage{
		id: "msg_" + session.NewMessageID()[:24], toolID: "srvtoolu_" + session.NewMessageID()[:24],
		model: model, query: query, text: formatSearch(query, out, now), results: []searchResultItem{},
	}
	if out != nil {
		for _, r := range out.Results {
			if r.URL == "" {
				continue
			}
			m.results = append(m.results, searchResultItem{Type: "web_search_result", Title: r.Title, URL: r.URL})
			if r.Snippet != "" {
				m.citations = append(m.citations, searchCitation{Type: "web_search_result_location", URL: r.URL, Title: r.Title, CitedText: r.Snippet})
			}
		}
	}
	return m
}

func (m *searchMessage) toolUse(input any) map[string]any {
	return map[string]any{"type": "server_tool_use", "id": m.toolID, "name": "web_search", "input": input}
}

func (m *searchMessage) toolResult() map[string]any {
	return map[string]any{"type": "web_search_tool_result", "tool_use_id": m.toolID, "content": m.results}
}

func (m *searchMessage) body() map[string]any {
	text := map[string]any{"type": "text", "text": m.text}
	if len(m.citations) > 0 {
		text["citations"] = m.citations
	}
	return map[string]any{
		"id": m.id, "type": "message", "role": "assistant", "model": m.model,
		"content":     []any{m.toolUse(map[string]string{"query": m.query}), m.toolResult(), text},
		"stop_reason": "end_turn", "stop_sequence": nil,
		"usage": map[string]int{"input_tokens": 0, "output_tokens": 0},
	}
}

func (m *searchMessage) writeStream(w http.ResponseWriter) {
	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-cache")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	event := func(name string, data map[string]any) {
		data["type"] = name
		raw, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, raw)
	}
	query, _ := json.Marshal(map[string]string{"query": m.query})
	event("message_start", map[string]any{"message": map[string]any{
		"id": m.id, "type": "message", "role": "assistant", "model": m.model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 0, "output_tokens": 0},
	}})
	event("content_block_start", map[string]any{"index": 0, "content_block": m.toolUse(map[string]any{})})
	event("content_block_delta", map[string]any{"index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(query)}})
	event("content_block_stop", map[string]any{"index": 0})
	event("content_block_start", map[string]any{"index": 1, "content_block": m.toolResult()})
	event("content_block_stop", map[string]any{"index": 1})
	event("content_block_start", map[string]any{"index": 2, "content_block": map[string]any{"type": "text", "text": ""}})
	event("content_block_delta", map[string]any{"index": 2, "delta": map[string]any{"type": "text_delta", "text": m.text}})
	event("content_block_stop", map[string]any{"index": 2})
	event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": "end_turn", "stop_sequence": nil},
		"usage": map[string]int{"output_tokens": 0}})
	event("message_stop", map[string]any{})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
}
