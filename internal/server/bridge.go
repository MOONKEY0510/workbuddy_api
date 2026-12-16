package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"

	"github.com/linguo2625469/workbuddy2api-panel/internal/convert"
)

var bridgeRegistry = builtin.Registry()

// anthropicMessagesBridge handles /v1/messages through the shared protocol
// translator so Claude Code thinking, tools and streaming events stay compatible.
func (h *Handler) anthropicMessagesBridge(w http.ResponseWriter, r *http.Request) {
	body, ok := h.readProtoBody(w, r)
	if !ok {
		return
	}
	if req, tool, query, isSearch := claudeCodeSearch(body); isSearch {
		h.anthropicSearch(w, r, req, tool, query)
		return
	}
	h.bridgeBody(w, r, sdktranslator.FormatClaude, body)
}

// openaiResponsesBridge handles Codex's Responses API, including custom tools
// such as apply_patch that have no direct Chat Completions representation.
func (h *Handler) openaiResponsesBridge(w http.ResponseWriter, r *http.Request) {
	body, ok := h.readProtoBody(w, r)
	if !ok {
		return
	}
	h.bridgeBody(w, r, sdktranslator.FormatOpenAIResponse, body)
}

func (h *Handler) bridgeBody(w http.ResponseWriter, r *http.Request, format sdktranslator.Format, body []byte) {
	var peek struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &peek); err != nil {
		writeBridgeError(w, format, http.StatusBadRequest, "invalid_request", "request body is not valid JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(peek.Model) == "" {
		writeBridgeError(w, format, http.StatusBadRequest, "invalid_request", "model is required")
		return
	}
	if !bridgeHasInput(format, body) {
		writeBridgeError(w, format, http.StatusBadRequest, "invalid_request", "input is empty")
		return
	}
	targets, _ := h.routeModel(r.Context(), peek.Model)
	if len(targets) == 0 {
		writeBridgeError(w, format, http.StatusNotFound, "model_not_found", "model is not available on this gateway")
		return
	}
	_, firstBare := resolveModel(targets[0])
	env := bridgeRegistry.TranslateRequestEnvelope(r.Context(), format, sdktranslator.FormatOpenAI, sdktranslator.RequestEnvelope{
		Format: format,
		Model:  firstBare,
		Stream: peek.Stream,
		Body:   body,
	})
	if env.Err != nil {
		writeBridgeError(w, format, http.StatusBadRequest, "invalid_request", env.Err.Error())
		return
	}
	next := r.Clone(withRoutedTargets(r.Context(), targets))
	next.Body = io.NopCloser(bytes.NewReader(env.Body))
	next.ContentLength = int64(len(env.Body))
	bw := &bridgeResponseWriter{
		ctx: r.Context(), dst: w, format: format, model: firstBare, original: body, translated: env.Body,
	}
	h.chatCompletions(bw, next)
	bw.finish()
}

func bridgeHasInput(format sdktranslator.Format, body []byte) bool {
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return false
	}
	if format == sdktranslator.FormatClaude {
		messages, _ := obj["messages"].([]any)
		return len(messages) > 0
	}
	if format == sdktranslator.FormatOpenAIResponse {
		switch input := obj["input"].(type) {
		case string:
			return strings.TrimSpace(input) != ""
		case []any:
			return len(input) > 0
		default:
			return false
		}
	}
	return true
}

func (h *Handler) doubledV1(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/v1/v1/messages") {
		writeBridgeError(w, sdktranslator.FormatClaude, http.StatusBadRequest, "invalid_base_url",
			"ANTHROPIC_BASE_URL must not end with /v1; Claude Code appends /v1/messages itself")
		return
	}
	writeOpenAIError(w, http.StatusBadRequest, "invalid_base_url", "Base URL contains an extra /v1 segment")
}

type bridgeResponseWriter struct {
	ctx        context.Context
	dst        http.ResponseWriter
	format     sdktranslator.Format
	model      string
	original   []byte
	translated []byte
	status     int
	streaming  bool
	pending    []byte
	buffer     bytes.Buffer
	state      any
	stopped    bool
}

func (w *bridgeResponseWriter) Header() http.Header { return w.dst.Header() }

func (w *bridgeResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if status == http.StatusOK && strings.HasPrefix(w.dst.Header().Get("Content-Type"), "text/event-stream") {
		w.streaming = true
		w.dst.WriteHeader(status)
	}
}

func (w *bridgeResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if !w.streaming {
		return w.buffer.Write(p)
	}
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			break
		}
		line := bytes.TrimRight(w.pending[:i], "\r")
		if err := w.translateLine(line); err != nil {
			return 0, err
		}
		w.pending = w.pending[i+1:]
	}
	return len(p), nil
}

func (w *bridgeResponseWriter) Flush() {
	if f, ok := w.dst.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *bridgeResponseWriter) translateLine(line []byte) error {
	if len(line) == 0 {
		return nil
	}
	if line[0] == ':' {
		_, err := w.dst.Write(append(append([]byte{}, line...), '\n', '\n'))
		return err
	}
	if !bytes.HasPrefix(line, []byte("data:")) || w.stopped {
		return nil
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if !bytes.Equal(payload, []byte("[DONE]")) {
		var frame struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(payload, &frame) == nil && len(frame.Error) > 0 && !bytes.Equal(frame.Error, []byte("null")) {
			w.stopped = true
			code, msg := bridgeErrorText(payload)
			_, err := w.dst.Write(bridgeStreamError(w.format, code, msg))
			return err
		}
	}
	sse := append([]byte("data: "), payload...)
	chunks := bridgeRegistry.TranslateStream(w.ctx, sdktranslator.FormatOpenAI, w.format, w.model, w.original, w.translated, sse, &w.state)
	for _, chunk := range chunks {
		if _, err := w.dst.Write(chunk); err != nil {
			return err
		}
	}
	return nil
}

func (w *bridgeResponseWriter) finish() {
	if w.streaming {
		if len(w.pending) > 0 {
			_ = w.translateLine(bytes.TrimRight(w.pending, "\r"))
			w.pending = nil
		}
		w.Flush()
		return
	}
	if w.status == 0 {
		return
	}
	w.dst.Header().Del("Content-Length")
	if w.status != http.StatusOK {
		code, msg := bridgeErrorText(w.buffer.Bytes())
		writeBridgeError(w.dst, w.format, w.status, code, msg)
		return
	}
	out := bridgeRegistry.TranslateNonStream(w.ctx, sdktranslator.FormatOpenAI, w.format, w.model, w.original, w.translated, w.buffer.Bytes(), &w.state)
	if len(out) == 0 {
		writeBridgeError(w.dst, w.format, http.StatusBadGateway, "upstream_parse", "cannot translate upstream response")
		return
	}
	w.dst.Header().Set("Content-Type", "application/json")
	w.dst.WriteHeader(http.StatusOK)
	_, _ = w.dst.Write(out)
}

func bridgeErrorText(raw []byte) (code, msg string) {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Hint    string `json:"gateway_hint"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Error.Message == "" {
		text := strings.TrimSpace(string(raw))
		if text == "" {
			text = "upstream request failed"
		}
		return "upstream_error", text
	}
	msg = envelope.Error.Message
	if envelope.Error.Hint != "" {
		msg += " (" + envelope.Error.Hint + ")"
	}
	switch value := envelope.Error.Code.(type) {
	case string:
		code = value
	case float64:
		code = strconv.FormatFloat(value, 'f', -1, 64)
	default:
		code = "upstream_error"
	}
	return code, msg
}

func writeBridgeError(w http.ResponseWriter, format sdktranslator.Format, status int, code, msg string) {
	info := convert.ErrorInfo{Status: status, Code: code, Message: msg}
	switch format {
	case sdktranslator.FormatClaude:
		status, body := convert.AnthropicError(info)
		writeJSON(w, status, body)
	case sdktranslator.FormatOpenAIResponse:
		status, body := convert.ResponsesError(info)
		writeJSON(w, status, body)
	default:
		writeOpenAIError(w, status, code, msg)
	}
}

func bridgeStreamError(format sdktranslator.Format, code, msg string) []byte {
	var event string
	var payload map[string]any
	if format == sdktranslator.FormatClaude {
		event = "error"
		payload = map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "api_error", "message": msg},
		}
	} else {
		if code == "" {
			code = "server_error"
		}
		event = "response.failed"
		payload = map[string]any{
			"type": "response.failed",
			"response": map[string]any{
				"object": "response",
				"status": "failed",
				"error":  map[string]any{"code": code, "message": msg},
			},
		}
	}
	raw, _ := json.Marshal(payload)
	return []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, raw))
}
