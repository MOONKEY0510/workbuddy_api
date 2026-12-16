package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/httpauth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/keys"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
)

type requestPrincipal struct {
	Admin   bool
	KeyID   string
	KeyName string
	Open    bool
}

type principalContextKey struct{}

func principalFrom(ctx context.Context) requestPrincipal {
	value, _ := ctx.Value(principalContextKey{}).(requestPrincipal)
	return value
}

func withPrincipal(ctx context.Context, principal requestPrincipal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

func (h *Handler) authenticateToken(token string) (requestPrincipal, *keys.Denied, bool) {
	master := h.loadLive().APIKey
	if master != "" && httpauth.VerifyToken(master, token) {
		return requestPrincipal{Admin: true, Open: true}, nil, true
	}
	if h.cfg.Keys != nil && strings.TrimSpace(token) != "" {
		key, denied := h.cfg.Keys.Authenticate(token)
		if denied == nil {
			return requestPrincipal{KeyID: key.ID, KeyName: key.Name}, nil, true
		}
		if denied.Code != "invalid_api_key" {
			return requestPrincipal{}, denied, false
		}
	}
	if master == "" && (h.cfg.Keys == nil || h.cfg.Keys.Count() == 0) {
		return requestPrincipal{Admin: true, Open: true}, nil, true
	}
	return requestPrincipal{}, &keys.Denied{Status: http.StatusUnauthorized, Code: "invalid_api_key", Message: "missing or invalid API key"}, false
}

type keyQuotaState struct {
	mu        sync.Mutex
	store     *keys.Store
	id        string
	admitted  time.Time
	succeeded bool
	recorded  bool
}

type keyQuotaContextKey struct{}

func quotaFrom(ctx context.Context) *keyQuotaState {
	value, _ := ctx.Value(keyQuotaContextKey{}).(*keyQuotaState)
	return value
}

func (q *keyQuotaState) record(tokens int64, credits float64, hasCredit bool) {
	if q == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.recorded {
		return
	}
	q.succeeded = true
	q.recorded = true
	q.store.Record(q.id, tokens, credits, hasCredit)
}

func (q *keyQuotaState) markSuccess() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.succeeded = true
	q.mu.Unlock()
}

func (q *keyQuotaState) settle() {
	if q == nil {
		return
	}
	q.mu.Lock()
	succeeded := q.succeeded
	q.mu.Unlock()
	if !succeeded {
		q.store.RefundRequest(q.id, q.admitted)
	}
}

func (h *Handler) beginKeyRequest(ctx context.Context, targets []string, model string) (context.Context, *keyQuotaState, *keys.Denied) {
	if existing := quotaFrom(ctx); existing != nil {
		return ctx, nil, nil
	}
	principal := principalFrom(ctx)
	if principal.KeyID == "" {
		return ctx, nil, nil
	}
	if h.cfg.Keys == nil {
		return ctx, nil, &keys.Denied{Status: http.StatusUnauthorized, Code: "key_deleted", Message: "API key store is unavailable"}
	}
	key, ok := h.cfg.Keys.Get(principal.KeyID)
	if !ok {
		return ctx, nil, &keys.Denied{Status: http.StatusUnauthorized, Code: "key_deleted", Message: "API key was deleted"}
	}
	if len(targets) > 0 {
		allowed := false
		for _, target := range targets {
			realm, bare := resolveModel(target)
			if key.AllowsTarget("workbuddy:"+realm) && (key.AllowsModel(bare) || key.AllowsModel(target)) {
				allowed = true
				break
			}
		}
		if !allowed {
			return ctx, nil, &keys.Denied{Status: http.StatusForbidden, Code: "key_model_not_allowed", Message: "this API key is not allowed to use the requested model or realm"}
		}
	} else if model != "" {
		realm, bare := resolveModel(model)
		if !key.AllowsTarget("workbuddy:"+realm) || (!key.AllowsModel(bare) && !key.AllowsModel(model)) {
			return ctx, nil, &keys.Denied{Status: http.StatusForbidden, Code: "key_model_not_allowed", Message: "this API key is not allowed to use the requested model or realm"}
		}
	}
	now := time.Now()
	if denied := h.cfg.Keys.Admit(key.ID, now); denied != nil {
		return ctx, nil, denied
	}
	state := &keyQuotaState{store: h.cfg.Keys, id: key.ID, admitted: now}
	return context.WithValue(ctx, keyQuotaContextKey{}, state), state, nil
}

// keyAllowedTargets applies a managed key's default realm and permissions to
// the ordered model candidates produced by model routing.
func (h *Handler) keyAllowedTargets(ctx context.Context, targets []string, original string) []string {
	principal := principalFrom(ctx)
	if principal.KeyID == "" || h.cfg.Keys == nil {
		return targets
	}
	key, ok := h.cfg.Keys.Get(principal.KeyID)
	if !ok {
		return nil
	}
	defaultTarget := key.DefaultTarget
	if defaultTarget == "" && len(key.AllowedTargets) == 1 {
		defaultTarget = key.AllowedTargets[0]
	}
	originalPrefixed := strings.HasPrefix(original, "cn:") || strings.HasPrefix(original, "global:")
	out := make([]string, 0, len(targets))
	for _, target := range targets {
		candidate := target
		if !originalPrefixed && !strings.HasPrefix(candidate, "cn:") && !strings.HasPrefix(candidate, "global:") {
			switch defaultTarget {
			case "workbuddy:global":
				candidate = "global:" + candidate
			case "workbuddy:cn":
				candidate = "cn:" + candidate
			}
		}
		realm, bare := resolveModel(candidate)
		if !key.AllowsTarget("workbuddy:" + realm) {
			continue
		}
		if !key.AllowsModel(bare) && !key.AllowsModel(candidate) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func (h *Handler) keyAccountScope(ctx context.Context) []string {
	principal := principalFrom(ctx)
	if principal.KeyID == "" || h.cfg.Keys == nil {
		return nil
	}
	key, ok := h.cfg.Keys.Get(principal.KeyID)
	if !ok {
		return nil
	}
	return key.Groups
}

func (h *Handler) keySearchRealm(ctx context.Context, fallback string) string {
	principal := principalFrom(ctx)
	if principal.KeyID == "" || h.cfg.Keys == nil {
		return fallback
	}
	key, ok := h.cfg.Keys.Get(principal.KeyID)
	if !ok {
		return fallback
	}
	target := key.DefaultTarget
	if target == "" && len(key.AllowedTargets) == 1 {
		target = key.AllowedTargets[0]
	}
	switch target {
	case "workbuddy:global":
		return "global"
	case "workbuddy:cn":
		return "cn"
	}
	return fallback
}

func (h *Handler) keyCallsLabel(ctx context.Context) string {
	principal := principalFrom(ctx)
	if principal.KeyID != "" {
		if principal.KeyName != "" {
			return principal.KeyName
		}
		return principal.KeyID
	}
	if principal.Admin && !principal.Open {
		return "管理员"
	}
	return ""
}

func writeKeyDenied(w http.ResponseWriter, denied *keys.Denied) {
	if denied == nil {
		return
	}
	status := denied.Status
	if status == 0 {
		status = http.StatusTooManyRequests
	}
	code := denied.Code
	if code == "" {
		code = "key_quota_exceeded"
	}
	if denied.RetryAfter > 0 {
		seconds := int64((denied.RetryAfter + time.Second - 1) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	}
	w.Header().Set("X-Should-Retry", "false")
	writeOpenAIError(w, status, code, denied.Message)
}

func (h *Handler) recordKeyUsage(ctx context.Context, delta pool.TokenUsageDelta, credit float64, hasCredit bool) {
	state := quotaFrom(ctx)
	if state == nil {
		return
	}
	total := delta.TotalTokens
	if !delta.HasTotalTokens {
		total = delta.PromptTokens + delta.CompletionTokens
	}
	state.record(total, credit, hasCredit)
}
