package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpRequestKey struct{}

type mcpSearchArgs struct {
	Query          string   `json:"query" jsonschema:"The search query to use"`
	AllowedDomains []string `json:"allowed_domains,omitempty" jsonschema:"Only include search results from these domains."`
	BlockedDomains []string `json:"blocked_domains,omitempty" jsonschema:"Never include search results from these domains"`
	Freshness      string   `json:"freshness,omitempty" jsonschema:"Filter search results by time range. Supports d[N], m[N], and y[N] for the last N calendar days, months, and years: d[N] N is 1-30; m[N] N is 1-12; y[N] N is 1-5. N may be omitted and defaults to 1."`
}

func (h *Handler) mcpHandler() http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{Name: ServiceName, Version: "1"}, nil)
	openWorld := true
	mcp.AddTool(srv, &mcp.Tool{
		Name: "web_search",
		Description: "Search the web and get the top results (title, link and snippet, up to 5). " +
			"Use it for current events, recent releases and anything beyond your knowledge cutoff.",
		Annotations: &mcp.ToolAnnotations{Title: "Web Search", ReadOnlyHint: true, OpenWorldHint: &openWorld},
	}, h.mcpWebSearch)
	inner := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
		DisableLocalhostProtection:   true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST only"})
			return
		}
		inner.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpRequestKey{}, r)))
	})
}

func (h *Handler) mcpWebSearch(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchArgs) (*mcp.CallToolResult, any, error) {
	r, _ := ctx.Value(mcpRequestKey{}).(*http.Request)
	st := newSearchStat(false)
	defer st.done()
	q := upstream.SearchQuery{
		Query: in.Query, AllowedDomains: in.AllowedDomains,
		BlockedDomains: in.BlockedDomains, Freshness: in.Freshness,
	}
	if err := q.Check(); err != nil {
		st.status = http.StatusBadRequest
		return nil, nil, errors.New(err.Error())
	}
	out, f := h.runSearchRequest(ctx, r, q, "", st)
	if f != nil {
		st.status = f.status
		return nil, nil, errors.New("web search failed: " + f.message())
	}
	st.status = http.StatusOK
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: formatSearch(in.Query, out, time.Now())}},
	}, nil, nil
}
