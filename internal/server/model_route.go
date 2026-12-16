package server

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

type routedTargetsKey struct{}

func routedTargetsFrom(ctx context.Context) ([]string, bool) {
	v, ok := ctx.Value(routedTargetsKey{}).([]string)
	return v, ok
}

func withRoutedTargets(ctx context.Context, targets []string) context.Context {
	return context.WithValue(ctx, routedTargetsKey{}, targets)
}

// modelCatalogHas checks the dynamic catalog first and falls back to the local
// seed/cache when an upstream probe is unavailable. The second return value
// says whether the catalog could be determined.
func (h *Handler) modelCatalogHas(id string) (bool, bool) {
	cn := h.fetchDynamicModels()
	if len(cn) > 0 {
		realm, bare := resolveModel(id)
		if realm == "cn" {
			for _, mi := range cn {
				if mi.ID == bare {
					return true, true
				}
			}
			return false, true
		}
		if realm == "global" {
			if !h.cfg.GlobalEnabled {
				return false, true
			}
			ids, _ := h.fetchGlobalModels()
			for _, name := range ids {
				if name == bare {
					return true, true
				}
			}
			return false, true
		}
	}
	// The directory is temporarily unavailable or no account can serve it.
	// Known seed/cache names are still protected from fallback routes.
	if upstreamCatalogContains(id) {
		return true, true
	}
	return false, false
}

// routeModel applies the live policy once for an inbound model name.
// It returns nil when the model is hidden or blocked. A false second result
// means the request was already routed and must not be resolved again.
func (h *Handler) routeModel(ctx context.Context, name string) ([]string, bool) {
	if prior, ok := routedTargetsFrom(ctx); ok {
		return prior, false
	}
	policy := h.loadLive().Routing
	if name == "" || policy == nil {
		return []string{name}, false
	}
	known := func(id string) bool {
		ok, _ := h.modelCatalogHas(id)
		return ok
	}
	var targets []string
	// Resolve only falls back on the catalog for rules without OverrideCatalog.
	// For wildcard rules with an unknown catalog, keep the concrete match.
	if p := policy; p != nil {
		targets = p.Resolve(name, known)
	}
	if targets == nil {
		return nil, true
	}
	if len(targets) > 0 && targets[0] != name {
		log.Printf("INFO: [server] model route %s -> %s", name, strings.Join(targets, " -> "))
	}
	return targets, true
}

func upstreamCatalogContains(id string) bool {
	_, bare := resolveModel(id)
	return upstream.ModelCatalogKnown(bare)
}

// routeErrorResponse is the common local error for an explicitly hidden or
// blocked model name.
func routeErrorResponse() (int, string, string) {
	return 404, "model_not_found", "model is not available on this gateway"
}

// dispatchRoutedCandidates tries each explicit route target in order, while
// preserving the existing account rotation inside each target. A target only
// advances to the next one before an upstream response has been committed to
// the client; once streaming starts, the response cannot be replayed safely.
func (h *Handler) dispatchRoutedCandidates(w http.ResponseWriter, r *http.Request, body []byte, stream bool, candidates []string) {
	r = r.WithContext(withRoutedTargets(r.Context(), candidates))
	var lastStatus int
	var lastBody []byte
	var lastHeader http.Header
	for i, target := range candidates {
		if r.Context().Err() != nil {
			return
		}
		cw := &routeCaptureWriter{header: make(http.Header), dst: w}
		next := r.Clone(withRoutedTargets(r.Context(), []string{target}))
		targetBody := rewriteModel(body, target)
		next.Body = io.NopCloser(bytes.NewReader(targetBody))
		next.ContentLength = int64(len(targetBody))
		h.chatCompletions(cw, next)
		if cw.committed {
			return
		}
		lastStatus, lastBody, lastHeader = cw.status, cw.body.Bytes(), cw.header
		if i == len(candidates)-1 || stream {
			break
		}
		// Only retry another model for errors that are tied to model availability.
		// A malformed request or a local credential/body error is returned as-is.
		if lastStatus != http.StatusServiceUnavailable && lastStatus != http.StatusNotFound {
			break
		}
	}
	for k, values := range lastHeader {
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	if lastStatus == 0 {
		lastStatus = http.StatusServiceUnavailable
	}
	w.WriteHeader(lastStatus)
	_, _ = w.Write(lastBody)
}

type routeCaptureWriter struct {
	header    http.Header
	body      bytes.Buffer
	status    int
	committed bool
	dst       http.ResponseWriter
}

func (w *routeCaptureWriter) Header() http.Header { return w.header }
func (w *routeCaptureWriter) WriteHeader(code int) {
	if !w.committed {
		w.status = code
		if w.dst != nil && code >= 200 && code < 300 {
			for k, values := range w.header {
				for _, v := range values {
					w.dst.Header().Add(k, v)
				}
			}
			w.dst.WriteHeader(code)
			w.committed = true
		}
	}
}
func (w *routeCaptureWriter) Write(p []byte) (int, error) {
	if !w.committed && w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.committed && w.dst != nil {
		return w.dst.Write(p)
	}
	return w.body.Write(p)
}

func (w *routeCaptureWriter) Flush() {
	if w.committed && w.dst != nil {
		if fl, ok := w.dst.(http.Flusher); ok {
			fl.Flush()
		}
	}
}
