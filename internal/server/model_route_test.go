package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/livecfg"
	"github.com/linguo2625469/workbuddy2api-panel/internal/modelroute"
)

func testRouting(t *testing.T, cfg modelroute.Config) *livecfg.Holder {
	t.Helper()
	p, err := modelroute.Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return livecfg.New(livecfg.Snapshot{Routing: p})
}

func resetTestModelCache(t *testing.T) {
	t.Helper()
	dynamicModelsCache.Lock()
	dynamicModelsCache.ids = nil
	dynamicModelsCache.fetched = time.Time{}
	dynamicModelsCache.lastFail = time.Time{}
	dynamicModelsCache.Unlock()
	t.Cleanup(func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids = nil
		dynamicModelsCache.fetched = time.Time{}
		dynamicModelsCache.lastFail = time.Time{}
		dynamicModelsCache.Unlock()
	})
}

func testRouteAuth(uid, token string) *auth.Auth {
	return &auth.Auth{UID: uid, AccessToken: token, ExpiresAt: 9999999999}
}

func routeTransport(models *[]string, failFirst bool) *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		var obj map[string]any
		_ = json.Unmarshal(body, &obj)
		if models != nil {
			*models = append(*models, obj["model"].(string))
		}
		if failFirst && obj["model"] == "glm-first" {
			return &http.Response{StatusCode: 500, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"code":500}`))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sseOK))}, nil
	})}
}

func TestModelRouteAliasRewritesOutbound(t *testing.T) {
	resetTestModelCache(t)
	var models []string
	up := newFakeUpstream(t, func(string) (int, string, bool) { return 200, sseOK, true })
	up.HTTP = routeTransport(&models, false)
	h := NewHandler(Config{
		Pool: testPoolWith(testRouteAuth("u1", "at")), Upstream: up, GlobalEnabled: true,
		Live: testRouting(t, modelroute.Config{Routes: []modelroute.Rule{{Match: "claude-*", Targets: []string{"cn:glm-*", "global:glm-*"}, OverrideCatalog: true}}}),
	})
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"claude-sonnet","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(models) != 1 || models[0] != "glm-sonnet" {
		t.Fatalf("code=%d models=%v body=%s", rec.Code, models, rec.Body)
	}
}

func TestModelRouteFallbackOnUnavailable(t *testing.T) {
	resetTestModelCache(t)
	var models []string
	up := newFakeUpstream(t, func(string) (int, string, bool) { return 200, sseOK, true })
	up.HTTP = routeTransport(&models, true)
	h := NewHandler(Config{
		Pool: testPoolWith(testRouteAuth("u1", "at")), Upstream: up, GlobalEnabled: true, MaxRotate: 2,
		Live: testRouting(t, modelroute.Config{Routes: []modelroute.Rule{{Match: "alias", Targets: []string{"cn:glm-first", "cn:glm-second"}, OverrideCatalog: true}}}),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"alias","messages":[{"role":"user","content":"hi"}]}`)))
	if rec.Code != http.StatusOK || len(models) < 2 || models[0] != "glm-first" || models[1] != "glm-second" {
		t.Fatalf("code=%d models=%v body=%s", rec.Code, models, rec.Body)
	}
}

func TestModelRouteCatalogVisibilityAndOverride(t *testing.T) {
	resetTestModelCache(t)
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		return 200, `{"code":0,"data":{"models":[{"id":"yes"},{"id":"no"},{"id":"existing"},{"id":"second"}],"agents":[{"name":"cli","models":["yes","no","existing","second"]}]}}`, false
	})
	h := NewHandler(Config{
		Pool: testPoolWith(testRouteAuth("u1", "at")), Upstream: up,
		Live: testRouting(t, modelroute.Config{
			Routes: []modelroute.Rule{
				{Match: "alias", Targets: []string{"cn:yes"}, OverrideCatalog: true},
				{Match: "existing", Targets: []string{"cn:second"}},
			},
			Models: modelroute.Visibility{Hidden: []string{"no"}, Blocked: []string{"cn:second"}},
		}),
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/models", nil))
	var out struct {
		Data []map[string]any `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	ids := map[string]string{}
	for _, row := range out.Data {
		ids[row["id"].(string)], _ = row["routed_to"].(string)
	}
	if _, ok := ids["cn:no"]; ok {
		t.Error("hidden model exposed")
	}
	if _, ok := ids["cn:second"]; ok {
		t.Error("blocked model exposed")
	}
	if ids["alias"] != "cn:yes" {
		t.Errorf("alias=%v rows=%v", ids["alias"], out.Data)
	}
	if ids["cn:existing"] != "" {
		t.Errorf("existing model was overridden without override_catalog: %v", ids)
	}
}

func TestModelRouteExplicitPrefixNotHijacked(t *testing.T) {
	p, err := modelroute.Compile(modelroute.Config{Routes: []modelroute.Rule{{Match: "*", Target: "cn:default", OverrideCatalog: true}}})
	if err != nil {
		t.Fatal(err)
	}
	got := p.Resolve("global:glm-5.2", func(string) bool { return false })
	if len(got) != 1 || got[0] != "global:glm-5.2" {
		t.Fatalf("explicit prefix was hijacked: %v", got)
	}
	hidden, err := modelroute.Compile(modelroute.Config{Models: modelroute.Visibility{Hidden: []string{"glm-5.2"}}})
	if err != nil {
		t.Fatal(err)
	}
	if hidden.Visible("cn:glm-5.2") || hidden.Visible("global:glm-5.2") || !hidden.Visible("cn:other") {
		t.Fatal("hidden visibility mismatch")
	}
}
