package panel

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// TestRetryableUpstreamErr 限流防护只重试「重试有意义」的错误类别：
// soft_rate/queue_wait/server/waf_block/not_found 重试；auth/业务/传输层不重试。
// 背景：上游 growth 域短窗限流（2026-11-13 实测连发 ~4 次即 429）曾把一键完成
// 的逐项查询全打到"查询失败"。
func TestRetryableUpstreamErr(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&upstream.Error{Kind: upstream.ErrSoftRate, Status: 429}, true},
		{&upstream.Error{Kind: upstream.ErrQueueWait}, true},
		{&upstream.Error{Kind: upstream.ErrServer, Status: 502}, true},
		{&upstream.Error{Kind: upstream.ErrWafBlock, Status: 403}, true},
		{&upstream.Error{Kind: upstream.ErrNotFound, Status: 404}, true},
		{&upstream.Error{Kind: upstream.ErrSessionDead, Status: 401}, false},
		{&upstream.Error{Kind: upstream.ErrHardCredit, Status: 402}, false},
		{&upstream.Error{Kind: upstream.ErrClient, Status: 400}, false},
		{&upstream.Error{Kind: upstream.ErrAccountFault}, false},
		{nil, false},
		{errors.New("read body: connection reset"), false}, // 传输层不进 Classify
		{fmt.Errorf("wrapped: %w", &upstream.Error{Kind: upstream.ErrSoftRate}), true},
	}
	for i, c := range cases {
		if got := retryableUpstreamErr(c.err); got != c.want {
			t.Errorf("case %d: retryable=%v want %v (err=%v)", i, got, c.want, c.err)
		}
	}
}

// TestListRetryWait 重试等待取值：上游明示 RetryAfter 优先（截到上限），否则取阶梯。
func TestListRetryWait(t *testing.T) {
	if got := listRetryWait(&upstream.Error{Kind: upstream.ErrSoftRate}, 0); got != listRetryLadder[0] {
		t.Errorf("无 RetryAfter 应取阶梯第 0 档，got %v", got)
	}
	if got := listRetryWait(&upstream.Error{Kind: upstream.ErrSoftRate, RetryAfter: 3 * time.Second}, 2); got != 3*time.Second {
		t.Errorf("有 RetryAfter 应遵从上游，got %v", got)
	}
	if got := listRetryWait(&upstream.Error{Kind: upstream.ErrQueueWait, RetryAfter: 10 * time.Minute}, 0); got != listRetryCap {
		t.Errorf("超长 RetryAfter 应截到上限 %v，got %v", listRetryCap, got)
	}
	if got := listRetryWait(errors.New("plain"), 1); got != listRetryLadder[1] {
		t.Errorf("非 *Error 应取阶梯第 1 档，got %v", got)
	}
}

// TestAutoActionRegistryIncludesCampaignExperts 2026-11 新版活动任务码必须已注册，
// 否则任务中心扫描判"不可自动化"→ 待办恒 0（本次故障的根因之一）。
func TestAutoActionRegistryIncludesCampaignExperts(t *testing.T) {
	for _, code := range []string{
		"expert_use_bowangwang", "expert_use_douyinyin", "expert_use_maidehao",
		"expert_use_shangjia_xuanchuan", "WorkBuddy_Valorant",
	} {
		if autoActionFor(code) == nil {
			t.Errorf("任务码 %s 应在 autoActions 注册表中", code)
		}
		if autoActionIndex(code) < 0 {
			t.Errorf("任务码 %s 应可参与队列依赖排序", code)
		}
	}
}
