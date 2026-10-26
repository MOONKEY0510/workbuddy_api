// model_rate_limit_test.go 模型级限流（6004/6008）不得升级为账号级冷却的回归测试。
package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// TestModelRateLimit6008DoesNotCooldownAccount 6008（现行模型级限流码）必须走
// 模型级冷却：账号整体保持可用，仅「该账号 × 该模型」被停到上游重置墙钟。
// 此前 IsModelRateLimit 只认 6004，6008 被误判成账号级软限流，整号被停数小时。
func TestModelRateLimit6008DoesNotCooldownAccount(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).In(upstream.SoftRateResetLoc()).Format("2006-01-02 15:04:05")
	body := `{"code":6008,"msg":"您的使用量已超出频率限制，将在 ` + reset + ` UTC+8 重置，您也可以切换其他模型继续使用。","requestId":"x"}`
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		return 429, body, false
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up, PromptMode: "passthrough"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"kimi-k3-1-pro","messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("code=%d want 429 body=%s", rec.Code, rec.Body)
	}
	st, _ := p.Status("u1")
	if st.Cooling {
		t.Fatalf("模型级限流不得冷却整个账号: %+v", st)
	}
	if len(st.RateLimitedModels) != 1 {
		t.Fatalf("应写模型级冷却台账: %+v", st.RateLimitedModels)
	}
	row := st.RateLimitedModels[0]
	if row.Model != "kimi-k3-1-pro" {
		t.Errorf("model=%q want kimi-k3-1-pro", row.Model)
	}
	if !strings.HasPrefix(row.Reason, "6008") {
		t.Errorf("reason=%q 应以实际业务码 6008 开头", row.Reason)
	}
	if !row.Until.After(time.Now()) {
		t.Errorf("模型级冷却应持续到上游重置墙钟之后: until=%v", row.Until)
	}
}

// TestModelRateLimit6004StillModelScoped 6004 旧码行为不变（防回归）。
func TestModelRateLimit6004StillModelScoped(t *testing.T) {
	reset := time.Now().Add(30 * time.Minute).In(upstream.SoftRateResetLoc()).Format("2006-01-02 15:04:05")
	body := `{"code":6004,"msg":"将在 ` + reset + ` UTC+8 重置"}`
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		return 429, body, false
	})
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up, PromptMode: "passthrough"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)))

	st, _ := p.Status("u1")
	if st.Cooling {
		t.Fatalf("6004 同样不得冷却整个账号: %+v", st)
	}
	if len(st.RateLimitedModels) != 1 || !strings.HasPrefix(st.RateLimitedModels[0].Reason, "6004") {
		t.Fatalf("6004 台账 reason 异常: %+v", st.RateLimitedModels)
	}
}
