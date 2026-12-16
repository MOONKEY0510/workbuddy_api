package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/calls"
	"github.com/linguo2625469/workbuddy2api-panel/internal/logfmt"
	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

const searchModel = "web_search"

type searchFailure struct {
	status int
	code   string
	msg    string
	hint   string
}

func (f *searchFailure) message() string {
	if f == nil {
		return "web search failed"
	}
	if f.hint == "" {
		return f.msg
	}
	return f.msg + " (" + f.hint + ")"
}

func newSearchStat(stream bool) *chatStat {
	mode := "sync"
	if stream {
		mode = "stream"
	}
	return &chatStat{start: time.Now(), model: searchModel, mode: mode, toks: -1}
}

func searchMeta(hdr http.Header) upstream.ChatMeta {
	meta := upstream.ChatMeta{
		ConversationID:        strings.TrimSpace(hdr.Get("X-Conversation-ID")),
		ConversationRequestID: strings.TrimSpace(hdr.Get("X-Conversation-Request-ID")),
		TraceID:               strings.TrimSpace(hdr.Get("X-Trace-ID")),
	}
	if meta.ConversationID == "" {
		meta.ConversationID = session.NewUUIDv7()
	}
	if meta.ConversationRequestID == "" {
		meta.ConversationRequestID = session.NewUUIDv7Hex()
	}
	return meta
}

func (h *Handler) searchRealm(model string) string {
	if realm, bare := resolveModel(model); bare != model {
		return realm
	}
	return "cn"
}

func (h *Handler) runSearch(ctx context.Context, q upstream.SearchQuery, model string, meta upstream.ChatMeta, st *chatStat) (*upstream.SearchOutcome, *searchFailure) {
	if err := q.Check(); err != nil {
		return nil, &searchFailure{status: http.StatusBadRequest, code: "invalid_request", msg: err.Error()}
	}
	if h.cfg.Pool == nil || h.cfg.Upstream == nil {
		return nil, &searchFailure{status: http.StatusServiceUnavailable, code: "no_healthy_account", msg: "all accounts are temporarily unavailable, please retry later", hint: upstream.NoHealthyAccountHint()}
	}
	if model != "" {
		targets, _ := h.routeModel(ctx, model)
		if len(targets) == 0 {
			return nil, &searchFailure{status: http.StatusNotFound, code: "model_not_found", msg: "model is not available on this gateway"}
		}
		targets = h.keyAllowedTargets(ctx, targets, model)
		if len(targets) == 0 {
			return nil, &searchFailure{status: http.StatusForbidden, code: "key_model_not_allowed", msg: "this API key is not allowed to use the requested model or realm"}
		}
		model = targets[0]
	}
	realm := h.searchRealm(model)
	if model == "" {
		realm = h.keySearchRealm(ctx, realm)
	}
	if realm == "global" && !h.cfg.GlobalEnabled {
		return nil, &searchFailure{status: http.StatusServiceUnavailable, code: "global_disabled", msg: "global realm is disabled by gateway configuration"}
	}
	tried := map[string]bool{}
	for uid := range h.cfg.Pool.UIDsOutsideGroups(h.keyAccountScope(ctx)) {
		tried[uid] = true
	}
	started := time.Now()
	var lastErr error
	attempts := 0
	failResult := func(err error) *searchFailure {
		var ue *upstream.Error
		switch {
		case errors.Is(err, context.Canceled):
			return &searchFailure{status: 499, code: "client_abort", msg: "search request was cancelled"}
		case errors.As(err, &ue):
			status := http.StatusBadGateway
			code := "search_failed"
			if ue.Kind == upstream.ErrSoftRate {
				status, code = http.StatusTooManyRequests, "rate_limit_exceeded"
			}
			msg := strings.TrimSpace(ue.Msg)
			if msg == "" {
				msg = "web search failed upstream"
			}
			return &searchFailure{status: status, code: code, msg: msg}
		case err != nil:
			return &searchFailure{status: http.StatusBadGateway, code: "search_failed", msg: "web search failed: " + err.Error()}
		default:
			return &searchFailure{status: http.StatusServiceUnavailable, code: "no_healthy_account", msg: "all accounts are temporarily unavailable, please retry later", hint: upstream.NoHealthyAccountHint()}
		}
	}
	for i := 0; i < h.cfg.MaxRotate; i++ {
		acct := h.cfg.Pool.PickExcludingForRealm(tried, "", realm)
		if acct == nil {
			break
		}
		tried[acct.UID] = true
		if !h.cfg.Pool.Acquire(acct.UID) {
			if !rotateBackoff(i, ctx) {
				break
			}
			continue
		}
		if st != nil {
			st.uid, st.nick = acct.UID, acct.Nickname
		}
		if acct.NeedsRefresh(h.cfg.RefreshSkew) {
			didRefresh, err := h.cfg.Upstream.RefreshTokenIfNeeded(acct, h.cfg.RefreshSkew)
			if err != nil {
				lastErr = err
				h.cfg.Pool.Release(acct.UID)
				var ue *upstream.Error
				if errors.As(err, &ue) && ue.Kind == upstream.ErrSessionDead {
					h.cfg.Pool.Disable(acct.UID, "refresh session dead")
				} else {
					h.cfg.Pool.NoteError(acct.UID)
				}
				if !rotateBackoff(i, ctx) {
					break
				}
				continue
			}
			if didRefresh {
				h.cfg.Pool.ClearSessionDead(acct.UID)
				if err := acct.SaveAtomic(); err != nil {
					log.Printf("ERR: [server] search refresh acct=%s: save auth failed: %v", logfmt.Label(acct.UID, acct.Nickname), err)
				}
			}
		}
		usedToken := acct.AccessTokenValue()
		attempts++
		if st != nil {
			st.attempts = attempts
		}
		out, err := h.cfg.Upstream.Search(ctx, acct, q, meta)
		if upstream.IsRefreshableError(err) && strings.TrimSpace(acct.RefreshTokenValue()) != "" {
			if ok, rerr := h.cfg.Upstream.RefreshAfter401(acct, usedToken); ok {
				h.cfg.Pool.ClearSessionDead(acct.UID)
				attempts++
				if st != nil {
					st.attempts = attempts
				}
				out, err = h.cfg.Upstream.Search(ctx, acct, q, meta)
			} else if rerr != nil {
				err = rerr
				var rue *upstream.Error
				if errors.As(rerr, &rue) && rue.Kind == upstream.ErrSessionDead {
					lastErr = rerr
					h.cfg.Pool.Release(acct.UID)
					h.cfg.Pool.Disable(acct.UID, "refresh session dead")
					if !rotateBackoff(i, ctx) {
						break
					}
					continue
				}
				log.Printf("WARN: [server] search refresh after 401 acct=%s: %v", logfmt.Label(acct.UID, acct.Nickname), rerr)
			}
		}
		h.cfg.Pool.Release(acct.UID)
		if err == nil {
			h.cfg.Pool.NoteSuccess(acct.UID)
			h.recordSearch(ctx, acct, meta, time.Since(started), true, http.StatusOK, "search", "")
			if st != nil {
				st.status = http.StatusOK
				st.ttfb = time.Since(st.start)
			}
			return out, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
		if st != nil {
			st.errMsg = ""
		}
		var ue *upstream.Error
		status := http.StatusBadGateway
		if errors.As(err, &ue) {
			status = ue.Status
		}
		if st != nil {
			st.errMsg = err.Error()
		}
		if errors.As(err, &ue) {
			switch ue.Kind {
			case upstream.ErrHardCredit, upstream.ErrSoftRate, upstream.ErrSessionDead, upstream.ErrAccountFault, upstream.ErrWafBlock:
				h.applyErrorPolicy(acct.UID, ue.Kind, ue.Msg, "", ue)
			default:
				// Endpoint failures do not prove the account is unhealthy.
			}
		} else if !isSearchTimeout(err) {
			h.cfg.Pool.NoteFailures(acct.UID)
		}
		h.recordSearch(ctx, acct, meta, time.Since(started), false, status, "search_failed", err.Error())
		if isSearchStop(err) || isSearchTimeout(err) {
			break
		}
		if ctx.Err() != nil || !rotateBackoff(i, ctx) {
			break
		}
	}
	if st != nil && st.status == 0 {
		st.status = http.StatusServiceUnavailable
	}
	return nil, failResult(lastErr)
}

func (h *Handler) runSearchRequest(ctx context.Context, r *http.Request, q upstream.SearchQuery, model string, st *chatStat) (*upstream.SearchOutcome, *searchFailure) {
	if !h.searchAuthorized(ctx, r) {
		return nil, &searchFailure{status: http.StatusUnauthorized, code: "invalid_api_key", msg: "missing or invalid API key"}
	}
	keyCtx, quota, denied := h.beginKeyRequest(ctx, nil, "")
	if denied != nil {
		return nil, &searchFailure{status: denied.Status, code: denied.Code, msg: denied.Message}
	}
	ctx = keyCtx
	if quota != nil {
		defer quota.settle()
	}
	var hdr http.Header
	if r != nil {
		hdr = r.Header
	}
	out, failure := h.runSearch(ctx, q, model, searchMeta(hdr), st)
	if failure == nil && quota != nil {
		quota.markSuccess()
	}
	return out, failure
}

func isSearchTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func isSearchStop(err error) bool {
	var ue *upstream.Error
	if !errors.As(err, &ue) {
		return false
	}
	switch ue.Kind {
	case upstream.ErrBadParams, upstream.ErrContentBlocked, upstream.ErrPromptTooLong, upstream.ErrImageInvalid:
		return true
	}
	return false
}

func (h *Handler) recordSearch(ctx context.Context, acct *auth.Auth, meta upstream.ChatMeta, latency time.Duration, ok bool, status int, kind, errMsg string) {
	if h.cfg.Calls != nil {
		entry := calls.Entry{
			UID: acct.UID, Nick: acct.Nickname, Realm: acct.Realm(), Model: searchModel,
			APIKey: h.keyCallsLabel(ctx),
			OK:     ok, Status: status, LatencyMs: latency.Milliseconds(), Kind: kind,
		}
		if !ok {
			entry.OK = false
			entry.Err = errMsg
		}
		h.cfg.Calls.Add(entry)
	}
}

func (h *Handler) searchAuthorized(ctx context.Context, r *http.Request) bool {
	principal := principalFrom(ctx)
	if principal.Admin || principal.KeyID != "" {
		return true
	}
	if r == nil {
		return h.loadLive().APIKey == "" && (h.cfg.Keys == nil || h.cfg.Keys.Count() == 0)
	}
	_, _, ok := h.authenticateToken(protoToken(r))
	return ok
}

func formatSearch(query string, out *upstream.SearchOutcome, now time.Time) string {
	if out == nil || len(out.Results) == 0 {
		if out != nil && out.Filtered {
			return `No safe search results found for query: "` + query + `"`
		}
		return `No search results found for query: "` + query + `"`
	}
	var b strings.Builder
	b.WriteString(`# Search Results for "` + query + "\"\n\n")
	for i, r := range out.Results {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "## %d. [%s](%s)\n\n%s\n\n**URL:** %s\n\n---", i+1, r.Title, r.URL, r.Snippet, r.URL)
	}
	plural := "s"
	if len(out.Results) == 1 {
		plural = ""
	}
	fmt.Fprintf(&b, "\n\n*Found %d result%s • Provider: %s • Search performed on %s*",
		len(out.Results), plural, out.Provider, now.UTC().Format(time.DateOnly))
	return b.String()
}
