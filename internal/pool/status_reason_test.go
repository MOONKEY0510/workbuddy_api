// status_reason_test.go status 的 reason 输出口径：只与当前不可用态绑定。
package pool

import (
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// TestStatusHidesStaleReason 冷却到期后 e.reason 会残留上一次原因（自然到期不清），
// 不应再下发给面板——否则「可用」账号旁边会挂一条 "429 rate limit" 的误导性备注
// （实测：70917534「可用 + 429 rate limit」）。
func TestStatusHidesStaleReason(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})

	p.mu.Lock()
	e := p.byUID["u1"]
	e.reason = "429 rate limit"
	e.until = time.Now().Add(-time.Minute)
	e.coolKind = CoolSoft
	p.mu.Unlock()

	st, _ := p.Status("u1")
	if st.Cooling {
		t.Fatalf("precondition: 应已过冷却期: %+v", st)
	}
	if st.Reason != "" {
		t.Fatalf("恢复可用后不得下发残留 reason: %q", st.Reason)
	}
}

// TestStatusKeepsReasonWhileCooling 冷却仍在时 reason 照常输出（运维需要原因）。
func TestStatusKeepsReasonWhileCooling(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})
	p.Cooldown("u1", CoolSoft, time.Hour, "429 rate limit")

	st, _ := p.Status("u1")
	if !st.Cooling {
		t.Fatalf("precondition: 应处于冷却: %+v", st)
	}
	if st.Reason != "429 rate limit" {
		t.Fatalf("冷却中应保留 reason: %q", st.Reason)
	}
}

// TestStatusKeepsReasonWhileDegraded 连败降权期间同样保留 reason（不可用态之一）。
func TestStatusKeepsReasonWhileDegraded(t *testing.T) {
	p := New("")
	p.Add(&auth.Auth{UID: "u1"})

	p.mu.Lock()
	e := p.byUID["u1"]
	e.reason = "consecutive failures"
	e.degradeUntil = time.Now().Add(30 * time.Minute)
	p.mu.Unlock()

	st, _ := p.Status("u1")
	if st.Cooling {
		t.Fatalf("降权不计入 Cooling（前端自行合并）: %+v", st)
	}
	if st.Reason != "consecutive failures" {
		t.Fatalf("降权期间应保留 reason: %q", st.Reason)
	}
}
