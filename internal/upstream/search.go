package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
)

const (
	searchPath              = "/agenttool/v1/search"
	searchTimeout           = 20 * time.Second
	searchMaxResults        = 5
	acceptEncodingNodeFetch = "br, gzip, deflate"
)

var searchFreshness = regexp.MustCompile(`^(?:d(?:[1-9]|[12]\d|30)?|m(?:[1-9]|1[0-2])?|y[1-5]?)$`)

// SearchQuery is the official WebSearch tool input.
type SearchQuery struct {
	Query          string   `json:"query"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	BlockedDomains []string `json:"blocked_domains,omitempty"`
	Freshness      string   `json:"freshness,omitempty"`
}

// Check mirrors the official validateParams limits.
func (q SearchQuery) Check() error {
	if strings.TrimSpace(q.Query) == "" {
		return errors.New("the 'query' parameter cannot be empty")
	}
	if utf8.RuneCountInString(strings.TrimSpace(q.Query)) < 2 {
		return errors.New("the 'query' parameter must be at least 2 characters long")
	}
	if q.Freshness != "" && !searchFreshness.MatchString(q.Freshness) {
		return errors.New("freshness must be d or d1-d30, m or m1-m12, or y or y1-y5")
	}
	return nil
}

type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
	Site    string `json:"site,omitempty"`
	Favicon string `json:"favicon,omitempty"`
}

type SearchOutcome struct {
	Provider       string
	Results        []SearchResult
	TotalResults   int
	ResponseTimeMs int64
	Filtered       bool
}

type searchBody struct {
	Query          string   `json:"query"`
	Type           string   `json:"type"`
	MaxResults     int      `json:"max_results"`
	AllowedDomains []string `json:"allowed_domains,omitempty"`
	Freshness      string   `json:"freshness,omitempty"`
}

// Search calls the Desktop CLI's built-in web search endpoint with one account.
// The caller owns account selection, token refresh and rotation.
func (c *Client) Search(ctx context.Context, a *auth.Auth, q SearchQuery, meta ChatMeta) (*SearchOutcome, error) {
	query := q.Query
	if len(q.BlockedDomains) > 0 {
		sites := make([]string, len(q.BlockedDomains))
		for i, d := range q.BlockedDomains {
			sites[i] = "-site:" + d
		}
		query += " (" + strings.Join(sites, " ") + ")"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(searchBody{
		Query: query, Type: "text2text", MaxResults: searchMaxResults,
		AllowedDomains: q.AllowedDomains, Freshness: q.Freshness,
	})
	body := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatBase(a)+searchPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if meta.ConversationID == "" {
		meta.ConversationID = session.NewUUIDv7()
	}
	c.searchHeaders(req, a, meta)
	resp, err := doDecoded(c.HTTP, req)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("search: read body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter, _ := ParseRetryAfter(resp.Header)
		return nil, &Error{Kind: Classify(resp.StatusCode, string(raw)), Status: resp.StatusCode, Msg: truncate(string(raw), 200), RetryAfter: retryAfter}
	}
	var env struct {
		Code           int            `json:"code"`
		Provider       string         `json:"provider"`
		Results        []SearchResult `json:"results"`
		TotalResults   int            `json:"total_results"`
		ResponseTimeMs int64          `json:"response_time_ms"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("search: parse response: %w (body: %s)", err, truncate(string(raw), 120))
	}
	if env.Code != 0 {
		kind := Classify(resp.StatusCode, string(raw))
		if kind == ErrNone {
			kind = ErrClient
		}
		retryAfter, _ := ParseRetryAfter(resp.Header)
		return nil, &Error{Kind: kind, Status: resp.StatusCode, Msg: truncate(string(raw), 200), RetryAfter: retryAfter}
	}
	return safeSearchResults(env.Provider, env.Results, env.TotalResults, env.ResponseTimeMs), nil
}

func safeSearchResults(provider string, results []SearchResult, total int, ms int64) *SearchOutcome {
	out := &SearchOutcome{Provider: provider, Results: []SearchResult{}, TotalResults: total, ResponseTimeMs: ms}
	for _, r := range results {
		if r.Title == "" {
			r.Title = "Untitled"
		}
		if r.URL != "" && !httpURL(r.URL) {
			continue
		}
		if r.Favicon != "" && !httpURL(r.Favicon) {
			r.Favicon = ""
		}
		out.Results = append(out.Results, r)
	}
	if len(out.Results) != len(results) {
		out.TotalResults = len(out.Results)
		out.Filtered = len(out.Results) == 0
	}
	return out
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// searchHeaders mirrors the headers sent by the Node fetch-based WebSearch tool.
func (c *Client) searchHeaders(req *http.Request, a *auth.Auth, meta ChatMeta) {
	v := c.clientVersion(a)
	ua := "CLI/" + v
	if c.UserAgent != "" {
		ua = c.UserAgent
	}
	h := req.Header
	h.Set("Accept", "application/json")
	h.Set("Content-Type", "application/json;charset=UTF-8")
	h.Set("X-Requested-With", "XMLHttpRequest")
	h.Set("User-Agent", ua)
	if at := a.AccessTokenValue(); at != "" {
		h.Set("Authorization", "Bearer "+at)
	}
	h.Set("X-Agent-Intent", "craft")
	h.Set("X-Agent-Runtime", "local-agent")
	if a == nil || !a.IsGlobal() {
		h.Set("X-Agent-Core", "agent-cli")
	}
	if meta.ConversationID != "" {
		h.Set("X-Conversation-ID", meta.ConversationID)
	}
	h.Set("X-Conversation-Request-ID", meta.ConversationRequestID)
	id := session.NewUUIDv7Hex()
	h.Set("X-Conversation-Message-ID", id)
	h.Set("X-Request-ID", id)
	h.Set("X-Product", "SaaS")
	if name := c.attributionClientName(); name != "SaaS" {
		h.Set("X-IDE-Type", name)
		h.Set("X-IDE-Name", name)
		h.Set("X-IDE-Version", v)
	}
	h.Set("X-User-Id", a.UID)
	h.Set("X-Department-Info", a.DepartmentValue())
	c.injectClientIdentity(req, a)
	h.Set("Accept-Language", "*")
	h.Set("Sec-Fetch-Mode", "cors")
	h.Set("Accept-Encoding", acceptEncodingNodeFetch)
}
