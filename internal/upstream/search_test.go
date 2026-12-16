package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

const searchOK = `{"query":"x","type":"text2text","provider":"p1","results":[{"title":"T","url":"https://a.example/1","snippet":"S"}],"total_results":1,"response_time_ms":12}`

func searchTestClient(fn rtFunc) *Client {
	c := &Client{
		HTTP:                 &http.Client{Transport: fn},
		ChatBaseCN:           "https://chat.example",
		ChatBaseGlobal:       "https://global.example",
		GlobalEnabled:        true,
		SanitizeFingerprints: true,
	}
	return c
}

func TestSearchRequestShape(t *testing.T) {
	var got *http.Request
	var body string
	c := searchTestClient(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
		return jsonResp(200, searchOK), nil
	})
	a := &auth.Auth{UID: "u1", AccessToken: "at-1", Domain: "www.workbuddy.cn"}
	q := SearchQuery{Query: "go 1.26 & <泛型>", AllowedDomains: []string{"go.dev"}, BlockedDomains: []string{"a.com", "b.com"}, Freshness: "m3"}
	if _, err := c.Search(context.Background(), a, q, ChatMeta{ConversationID: "conv-1", ConversationRequestID: "rid-1"}); err != nil {
		t.Fatal(err)
	}
	if got.Method != http.MethodPost || got.URL.String() != "https://chat.example/agenttool/v1/search" {
		t.Errorf("request = %s %s", got.Method, got.URL)
	}
	if want := `{"query":"go 1.26 & <泛型> (-site:a.com -site:b.com)","type":"text2text","max_results":5,"allowed_domains":["go.dev"],"freshness":"m3"}`; body != want {
		t.Errorf("body = %s\nwant %s", body, want)
	}
	id := got.Header.Get("X-Request-ID")
	if len(id) != 32 || strings.Contains(id, "-") {
		t.Errorf("X-Request-ID = %q", id)
	}
	if got.Header.Get("User-Agent") != "CLI/"+defaultClientVersionCN ||
		got.Header.Get("X-Agent-Intent") != "craft" ||
		got.Header.Get("X-Agent-Runtime") != "local-agent" ||
		got.Header.Get("X-Agent-Core") != "agent-cli" ||
		got.Header.Get("X-Conversation-ID") != "conv-1" ||
		got.Header.Get("X-Conversation-Request-ID") != "rid-1" ||
		got.Header.Get("Authorization") != "Bearer at-1" ||
		got.Header.Get("X-Department-Info") != "" ||
		got.Header.Get("Accept-Encoding") != "br, gzip, deflate" ||
		got.Header.Get("Sec-Fetch-Mode") != "cors" ||
		got.Header.Get("Accept-Language") != "*" {
		t.Errorf("headers = %v", got.Header)
	}

	g := &auth.Auth{UID: "g1", AccessToken: "at-g", Domain: "www.workbuddy.ai", EnterpriseID: "e1", DepartmentFullName: "研发部"}
	if _, err := c.Search(context.Background(), g, SearchQuery{Query: "ab"}, ChatMeta{}); err != nil {
		t.Fatal(err)
	}
	if want := `{"query":"ab","type":"text2text","max_results":5}`; body != want {
		t.Errorf("minimal body = %s", body)
	}
	h := got.Header
	if got.URL.String() != "https://global.example/agenttool/v1/search" ||
		h.Get("X-Agent-Core") != "" || h.Get("User-Agent") != "CLI/"+defaultClientVersionGlobal ||
		h.Get("X-IDE-Version") != defaultClientVersionGlobal ||
		h.Get("X-Department-Info") != "研发部" || h.Get("X-Enterprise-Id") != "" {
		t.Errorf("global headers = %v URL=%s", h, got.URL)
	}

	c.ClientVersion = "9.9.9"
	if _, err := c.Search(context.Background(), a, SearchQuery{Query: "ab"}, ChatMeta{}); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("User-Agent") != "CLI/9.9.9" || got.Header.Get("X-IDE-Version") != "9.9.9" {
		t.Errorf("client version headers = %v", got.Header)
	}
	c.UserAgent, c.ClientName = "custom-ua", "SaaS"
	if _, err := c.Search(context.Background(), a, SearchQuery{Query: "ab"}, ChatMeta{}); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("User-Agent") != "custom-ua" || got.Header.Get("X-IDE-Name") != "" || got.Header.Get("X-Client-Version") != "" {
		t.Errorf("override headers = %v", got.Header)
	}
}

func TestSearchResultFiltering(t *testing.T) {
	cases := []struct {
		name string
		body string
		want SearchOutcome
	}{
		{"plain", searchOK, SearchOutcome{Provider: "p1", TotalResults: 1, ResponseTimeMs: 12, Results: []SearchResult{{Title: "T", URL: "https://a.example/1", Snippet: "S"}}}},
		{"filter", `{"provider":"p2","total_results":9,"results":[{"url":"http://b.example","snippet":"s1","site":"B","favicon":"ftp://b.example/i.ico"},{"title":"bad","url":"javascript:alert(1)"},{"title":"nohost","url":"https://"},{"title":"nolink","favicon":"https://c.example/i.png"}]}`, SearchOutcome{Provider: "p2", TotalResults: 2, Results: []SearchResult{{Title: "Untitled", URL: "http://b.example", Snippet: "s1", Site: "B"}, {Title: "nolink", Favicon: "https://c.example/i.png"}}}},
		{"all filtered", `{"provider":"p3","total_results":1,"results":[{"title":"x","url":"file:///etc/passwd"}]}`, SearchOutcome{Provider: "p3", Results: []SearchResult{}, Filtered: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := searchTestClient(func(*http.Request) (*http.Response, error) { return jsonResp(200, tc.body), nil })
			got, err := c.Search(context.Background(), &auth.Auth{AccessToken: "at"}, SearchQuery{Query: "ab"}, ChatMeta{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*got, tc.want) {
				t.Errorf("got %+v want %+v", *got, tc.want)
			}
		})
	}
}

func TestSearchErrorsAndValidation(t *testing.T) {
	if err := (SearchQuery{Query: " a "}).Check(); err == nil {
		t.Error("short query accepted")
	}
	if err := (SearchQuery{Query: "ok", Freshness: "d31"}).Check(); err == nil {
		t.Error("bad freshness accepted")
	}
	for _, tc := range []struct {
		status int
		body   string
		kind   ErrKind
	}{
		{400, `{"code":15003,"msg":"unsupported search type"}`, ErrClient},
		{200, `{"code":15999,"msg":"search failed"}`, ErrClient},
		{429, `{"code":6004,"msg":"rate limit"}`, ErrSoftRate},
	} {
		c := searchTestClient(func(*http.Request) (*http.Response, error) { return jsonResp(tc.status, tc.body), nil })
		_, err := c.Search(context.Background(), &auth.Auth{AccessToken: "at"}, SearchQuery{Query: "ab"}, ChatMeta{})
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != tc.kind {
			t.Errorf("status %d err=%v kind want %v", tc.status, err, tc.kind)
		}
	}
	c := searchTestClient(func(*http.Request) (*http.Response, error) { return jsonResp(200, "<html>"), nil })
	if _, err := c.Search(context.Background(), &auth.Auth{}, SearchQuery{Query: "ab"}, ChatMeta{}); err == nil {
		t.Error("invalid JSON accepted")
	}
	_ = json.Valid
}
