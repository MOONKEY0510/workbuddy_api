package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/calls"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

const searchReply = `{"provider":"bocha","results":[
{"title":"Go 1.26 发布","url":"https://go.dev/blog/go1.26","snippet":"Go 1.26 带来了……"},
{"title":"没有链接的条目","snippet":"只有摘要"}],"total_results":2,"response_time_ms":30}`

type searchCall struct {
	path, token, body string
	header            http.Header
}

type searchRig struct {
	mu          sync.Mutex
	calls       []searchCall
	reply       map[string]func() (*http.Response, error)
	withRefresh bool
}

func (s *searchRig) client() *upstream.Client {
	return &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var b []byte
			if r.Body != nil {
				b, _ = io.ReadAll(r.Body)
			}
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			s.mu.Lock()
			s.calls = append(s.calls, searchCall{path: r.URL.Path, token: tok, body: string(b), header: r.Header.Clone()})
			fn := s.reply[tok]
			s.mu.Unlock()
			if r.URL.Path != "/agenttool/v1/search" {
				if s.withRefresh && strings.Contains(r.URL.Path, "/refresh") {
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"accessToken":"at-new","refreshToken":"rt-new","expiresIn":3600}}`))}, nil
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sseOK))}, nil
			}
			if fn != nil {
				return fn()
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(searchReply))}, nil
		})},
		ChatBaseCN: "https://fake.example", BillingBaseCN: "https://fake.example",
		ChatBaseGlobal: "https://global.example", GlobalEnabled: true,
	}
}

func (s *searchRig) searches() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.calls {
		if c.path == "/agenttool/v1/search" {
			out = append(out, c.token)
		}
	}
	return out
}

func (s *searchRig) last() searchCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[len(s.calls)-1]
}

func replyWith(status int, body string) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
}

func newSearchHandler(t *testing.T, rig *searchRig, opts ...func(*Config)) (*Handler, *calls.Ring) {
	t.Helper()
	p := testPoolWith(
		&auth.Auth{UID: "a", AccessToken: "at-a", ExpiresAt: 9999999999},
		&auth.Auth{UID: "b", AccessToken: "at-b", ExpiresAt: 9999999999},
	)
	ring := calls.NewRing(20)
	cfg := Config{Pool: p, Upstream: rig.client(), Calls: ring, MaxRotate: 3, GlobalEnabled: true}
	for _, opt := range opts {
		opt(&cfg)
	}
	return NewHandler(cfg), ring
}

const searchMessagesBody = `{"model":"glm-5.2","max_tokens":10,"messages":[{"role":"user","content":"Go 1.26"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`

func postSearch(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestClaudeCodeWebSearchIntercepted(t *testing.T) {
	rig := &searchRig{}
	h, _ := newSearchHandler(t, rig)
	body := `{"model":"glm-5.2","max_tokens":10,"stream":false,"messages":[{"role":"user","content":"Perform a web search for the query: Go 1.26"}],"tools":[{"type":"web_search_20250305","name":"web_search","allowed_domains":["go.dev"]}]}`
	rec := postSearch(h, "/v1/messages", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid response: %v", err)
	}
	content := out["content"].([]any)
	if len(content) != 3 || content[0].(map[string]any)["type"] != "server_tool_use" ||
		content[1].(map[string]any)["type"] != "web_search_tool_result" ||
		content[2].(map[string]any)["type"] != "text" {
		t.Fatalf("content=%v", content)
	}
	results := content[1].(map[string]any)["content"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["url"] != "https://go.dev/blog/go1.26" {
		t.Errorf("results=%v", results)
	}
	if got := strings.Join(rig.searches(), ","); got != "at-a" {
		t.Errorf("searches=%s", got)
	}
	call := rig.last()
	if !strings.Contains(call.body, `"query":"Go 1.26"`) || !strings.Contains(call.body, `"allowed_domains":["go.dev"]`) {
		t.Errorf("upstream body=%s", call.body)
	}
}

func TestClaudeCodeWebSearchStream(t *testing.T) {
	rig := &searchRig{}
	h, _ := newSearchHandler(t, rig)
	body := `{"model":"glm-5.2","max_tokens":10,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"Perform a web search for the query: Go"}]}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`
	rec := postSearch(h, "/v1/messages", body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("code=%d ct=%s body=%s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	for _, want := range []string{"event: message_start", "event: content_block_delta", `"type":"web_search_tool_result"`, "event: message_stop"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q: %s", want, rec.Body)
		}
	}
}

func TestCustomWebSearchFunctionToolIsNotIntercepted(t *testing.T) {
	rig := &searchRig{}
	h, _ := newSearchHandler(t, rig)
	body := `{"model":"glm-5.2","max_tokens":10,"messages":[{"role":"user","content":"Perform a web search for the query: Go"}],"tools":[{"name":"web_search","description":"client function","input_schema":{"type":"object","properties":{"query":{"type":"string"}}}}]}`
	rec := postSearch(h, "/v1/messages", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if got := rig.searches(); len(got) != 0 {
		t.Fatalf("custom tool was intercepted: %v", got)
	}
}

func TestSearchMessagesEndpointStreamAndNonStream(t *testing.T) {
	rig := &searchRig{}
	h, _ := newSearchHandler(t, rig)
	rec := postSearch(h, "/v1/search/messages", searchMessagesBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	stream := strings.Replace(searchMessagesBody, `"max_tokens":10`, `"stream":true,"max_tokens":10`, 1)
	rec = postSearch(h, "/v1/search/messages", stream)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: web_search_tool_result") && !strings.Contains(rec.Body.String(), `"type":"web_search_tool_result"`) {
		t.Fatalf("stream code=%d body=%s", rec.Code, rec.Body)
	}
	bad := postSearch(h, "/v1/search/messages", `{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)
	if bad.Code != http.StatusBadRequest {
		t.Errorf("missing tool code=%d", bad.Code)
	}
	if bad.Header().Get("X-Should-Retry") == "" {
		t.Error("missing X-Should-Retry")
	}
}

func TestSearch401RefreshReplaysOnce(t *testing.T) {
	rig := &searchRig{withRefresh: true}
	h, _ := newSearchHandler(t, rig, func(c *Config) {
		c.Pool = testPoolWith(&auth.Auth{UID: "a", AccessToken: "at-a", RefreshToken: "rt-a", ExpiresAt: 9999999999})
	})
	// First request gets a 401, refresh runs, replay uses the new access token.
	// The search rig is replaced after the first call by swapping its map below.
	rig.reply = map[string]func() (*http.Response, error){
		"at-a": replyWith(401, `{"code":401,"msg":"expired"}`),
	}
	// The rig's default success response is used by the replay when the token changes.
	h.cfg.Upstream = rig.client()
	rec := postSearch(h, "/v1/search/messages", searchMessagesBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if got := strings.Join(rig.searches(), ","); !strings.HasPrefix(got, "at-a,") {
		t.Fatalf("searches=%s", got)
	}
}

func TestSearchUnavailableDoesNotPoisonChatPool(t *testing.T) {
	rig := &searchRig{reply: map[string]func() (*http.Response, error){
		"at-a": replyWith(502, `bad gateway`), "at-b": replyWith(502, `bad gateway`),
	}}
	h, ring := newSearchHandler(t, rig)
	rec := postSearch(h, "/v1/search/messages", searchMessagesBody)
	if rec.Code != http.StatusBadGateway && rec.Code != 529 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	st, _ := h.cfg.Pool.Status("a")
	if st.Cooling || st.Disabled {
		t.Fatalf("search failure poisoned chat pool: %+v", st)
	}
	if got := strings.Join(rig.searches(), ","); got != "at-a,at-b" {
		t.Errorf("searches=%s", got)
	}
	if len(ring.List()) != 2 || ring.List()[0].Model != "web_search" {
		t.Errorf("calls=%+v", ring.List())
	}
}

func TestSearchMessagesAttributionFailure(t *testing.T) {
	rig := &searchRig{reply: map[string]func() (*http.Response, error){
		"at-a": replyWith(500, `{"code":500,"msg":"upstream failed"}`),
		"at-b": replyWith(500, `{"code":500,"msg":"upstream failed"}`),
	}}
	// A failed search returns the Anthropic error envelope and tells Claude Code
	// not to retry immediately.
	h, _ := newSearchHandler(t, rig)
	rec := postSearch(h, "/v1/search/messages", searchMessagesBody)
	if rec.Code < 400 || rec.Header().Get("X-Should-Retry") != "false" {
		t.Fatalf("code=%d header=%s body=%s", rec.Code, rec.Header().Get("X-Should-Retry"), rec.Body)
	}
}

func mcpPost(t *testing.T, h http.Handler, body string, hdr ...string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func mcpToolResult(t *testing.T, out map[string]any) (string, bool) {
	t.Helper()
	res, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", out)
	}
	content := res["content"].([]any)
	isErr, _ := res["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

const mcpCall = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"web_search","arguments":%s}}`

func TestMCPWebSearch(t *testing.T) {
	rig := &searchRig{}
	h, _ := newSearchHandler(t, rig, func(c *Config) { c.APIKey = "sk-admin" })
	admin := []string{"Authorization", "Bearer sk-admin"}

	rec, out := mcpPost(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, admin...)
	info, _ := out["result"].(map[string]any)["serverInfo"].(map[string]any)
	if rec.Code != 200 || info["name"] != ServiceName {
		t.Fatalf("initialize: code=%d body=%s", rec.Code, rec.Body)
	}
	_, out = mcpPost(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, admin...)
	tools := out["result"].(map[string]any)["tools"].([]any)
	tool := tools[0].(map[string]any)
	schema := tool["inputSchema"].(map[string]any)
	if len(tools) != 1 || tool["name"] != "web_search" || schema["properties"].(map[string]any)["freshness"] == nil {
		t.Fatalf("tools/list: %v", out)
	}
	_, out = mcpPost(t, h, strings.Replace(mcpCall, "%s", `{"query":"go 1.26","allowed_domains":["go.dev"],"freshness":"m1"}`, 1), append(admin, "X-Conversation-ID", "conv-9")...)
	if text, isErr := mcpToolResult(t, out); isErr || !strings.HasPrefix(text, `# Search Results for "go 1.26"`) {
		t.Fatalf("tools/call: %v", out)
	}
	if call := rig.last(); call.body != `{"query":"go 1.26","type":"text2text","max_results":5,"allowed_domains":["go.dev"],"freshness":"m1"}` || call.header.Get("X-Conversation-ID") != "conv-9" {
		t.Errorf("upstream request: %+v", call)
	}
	_, out = mcpPost(t, h, strings.Replace(mcpCall, "%s", `{"query":"go","freshness":"w2"}`, 1), admin...)
	if text, isErr := mcpToolResult(t, out); !isErr || !strings.Contains(text, "freshness") {
		t.Errorf("freshness error: %s", text)
	}
	rig.reply = map[string]func() (*http.Response, error){
		"at-a": replyWith(502, `bad gateway`), "at-b": replyWith(502, `bad gateway`),
	}
	_, out = mcpPost(t, h, strings.Replace(mcpCall, "%s", `{"query":"go 1.26"}`, 1), admin...)
	if text, isErr := mcpToolResult(t, out); !isErr || !strings.HasPrefix(text, "web search failed: bad gateway") {
		t.Errorf("search error: %s", text)
	}
	if rec, _ := mcpPost(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); rec.Code != 401 {
		t.Errorf("missing key: code=%d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/mcp", nil)
	req.Header.Set("Authorization", "Bearer sk-admin")
	get := httptest.NewRecorder()
	h.ServeHTTP(get, req)
	if get.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: code=%d", get.Code)
	}
}
