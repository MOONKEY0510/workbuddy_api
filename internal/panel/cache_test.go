package panel

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

// TestWriteJSONCachedConditional 轮询接口的条件请求：内容未变回 304 且不带 body。
//
// 为什么需要：面板每 5s 轮询 overview/logs/calls/keys，绝大多数周期里数据没变。
// 没有 ETag 就得每次整包序列化 + 传输 + 浏览器解析（300 条调用记录约 60KB）。
// 304 让这些周期只剩一个空响应。
func TestWriteJSONCachedConditional(t *testing.T) {
	payload := map[string]any{"entries": []string{"a", "b"}, "cap": 300}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/panel/api/calls", nil)
	writeJSONCached(rec, req, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("首次请求 code=%d want 200", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("缺少 ETag：客户端无从发起条件请求")
	}
	if !strings.HasPrefix(etag, "W/") {
		t.Errorf("ETag=%q 应为弱校验器（W/ 前缀）", etag)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Errorf("Cache-Control=%q 应含 no-cache（允许缓存但每次回源校验）", cc)
	}
	firstBody := rec.Body.String()

	// 带 If-None-Match 命中 → 304，空 body。
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/panel/api/calls", nil)
	req2.Header.Set("If-None-Match", etag)
	writeJSONCached(rec2, req2, payload)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("条件请求 code=%d want 304", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Errorf("304 不应带 body，实际 %d 字节", rec2.Body.Len())
	}

	// 内容变化 → 200 + 新 ETag。
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("GET", "/panel/api/calls", nil)
	req3.Header.Set("If-None-Match", etag)
	writeJSONCached(rec3, req3, map[string]any{"entries": []string{"a", "b", "c"}, "cap": 300})
	if rec3.Code != http.StatusOK {
		t.Fatalf("数据变化后 code=%d want 200", rec3.Code)
	}
	if rec3.Header().Get("ETag") == etag {
		t.Error("数据变化后 ETag 应随之变化")
	}
	if rec3.Body.String() == firstBody {
		t.Error("数据变化后 body 应不同")
	}
}

// TestETagMatches If-None-Match 的解析：多值、弱校验器前缀、* 通配、q 无关。
func TestETagMatches(t *testing.T) {
	const etag = `W/"abc"`
	cases := []struct {
		inm  string
		want bool
	}{
		{etag, true},
		{`"abc"`, true},            // 忽略 W/ 前缀
		{`"other", W/"abc"`, true}, // 逗号分隔多值
		{`*`, true},                // 通配
		{`"other"`, false},         // 不匹配
		{``, false},                // 空
		{`W/"abc" , "x"`, true},    // 带空格
		{`W/"abcdef"`, false},      // 前缀相同但值不同
	}
	for _, c := range cases {
		if got := etagMatches(c.inm, etag); got != c.want {
			t.Errorf("etagMatches(%q, %q)=%v want %v", c.inm, etag, got, c.want)
		}
	}
}

// TestWriteJSONCachedVolatile 易变字段（uptime_sec）不参与 ETag 计算。
//
// 为什么需要：overview 的 uptime_sec 每秒都变，按整包算 ETag 时 5s 一次的轮询
// 永远命中不了 304（实测每周期都是 200 + 整包）。忽略该字段后，"账号状态没变"
// 才真正变成空响应；业务数据变化仍会换 ETag。
func TestWriteJSONCachedVolatile(t *testing.T) {
	mk := func(uptime int, healthy int) map[string]any {
		return map[string]any{"uptime_sec": uptime, "healthy": healthy, "total": 6}
	}

	rec := httptest.NewRecorder()
	writeJSONCachedVolatile(rec, httptest.NewRequest("GET", "/panel/api/overview", nil), mk(100, 6), "uptime_sec")
	etag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || etag == "" {
		t.Fatalf("code=%d etag=%q", rec.Code, etag)
	}
	// 响应体仍带最新的 uptime（前端据此显示"已运行 N 分钟"）。
	if !strings.Contains(rec.Body.String(), `"uptime_sec":100`) {
		t.Errorf("响应体应含 uptime_sec:100，实际 %s", rec.Body.String())
	}

	// 只有 uptime 变了 → 304。
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/panel/api/overview", nil)
	req2.Header.Set("If-None-Match", etag)
	writeJSONCachedVolatile(rec2, req2, mk(999, 6), "uptime_sec")
	if rec2.Code != http.StatusNotModified {
		t.Errorf("仅 uptime 变化时应 304，实际 %d（etag=%q）", rec2.Code, rec2.Header().Get("ETag"))
	}

	// 业务数据变了 → 200 + 新 ETag。
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("GET", "/panel/api/overview", nil)
	req3.Header.Set("If-None-Match", etag)
	writeJSONCachedVolatile(rec3, req3, mk(100, 5), "uptime_sec")
	if rec3.Code != http.StatusOK {
		t.Errorf("业务数据变化应 200，实际 %d", rec3.Code)
	}
	if rec3.Header().Get("ETag") == etag {
		t.Error("业务数据变化后 ETag 应改变")
	}
}

// TestStaticAssetCompressionAndETag 静态资源按 Accept-Encoding 走预压缩体，并带
// 随编码变化的强 ETag（否则代理可能把 brotli 实体喂给只认 gzip 的客户端）。
func TestStaticAssetCompressionAndETag(t *testing.T) {
	p := newTestPanel()

	get := func(acceptEncoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/panel/app.js", nil)
		if acceptEncoding != "" {
			req.Header.Set("Accept-Encoding", acceptEncoding)
		}
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		return rec
	}

	plain := get("")
	if plain.Code != http.StatusOK || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("无 Accept-Encoding：code=%d enc=%q", plain.Code, plain.Header().Get("Content-Encoding"))
	}
	br := get("gzip, deflate, br")
	if br.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("支持 br 时应返回 brotli，实际 %q", br.Header().Get("Content-Encoding"))
	}
	gz := get("gzip, deflate")
	if gz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("只支持 gzip 时应返回 gzip，实际 %q", gz.Header().Get("Content-Encoding"))
	}
	if br.Header().Get("Vary") != "Accept-Encoding" {
		t.Error("应声明 Vary: Accept-Encoding")
	}
	// 三种表示的 ETag 互不相同。
	etags := map[string]bool{
		plain.Header().Get("ETag"): true,
		br.Header().Get("ETag"):    true,
		gz.Header().Get("ETag"):    true,
	}
	if len(etags) != 3 {
		t.Errorf("不同编码应带不同 ETag，实际 %v", etags)
	}
	// 压缩体确实能解回原文。
	if !strings.Contains(plain.Body.String(), "'use strict'") {
		t.Error("原文内容异常")
	}
	zr := brotli.NewReader(strings.NewReader(br.Body.String()))
	raw, err := io.ReadAll(zr)
	if err != nil || !strings.Contains(string(raw), "'use strict'") {
		t.Errorf("brotli 解压失败或内容不符: %v", err)
	}
	gr, err := gzip.NewReader(strings.NewReader(gz.Body.String()))
	if err != nil {
		t.Fatalf("gzip 解压失败: %v", err)
	}
	rawGz, err := io.ReadAll(gr)
	if err != nil || !strings.Contains(string(rawGz), "'use strict'") {
		t.Errorf("gzip 内容不符: %v", err)
	}
	// 压缩确实变小了。
	if br.Body.Len() >= plain.Body.Len() {
		t.Errorf("brotli 应小于原文：%d >= %d", br.Body.Len(), plain.Body.Len())
	}
}

// TestStaticAssetConditional 静态资源带 If-None-Match 时回 304（升级二进制后
// 内容哈希变化 → ETag 变化 → 必然回源，不会用旧前端）。
func TestStaticAssetConditional(t *testing.T) {
	p := newTestPanel()
	req := httptest.NewRequest("GET", "/panel/ui/console.css", nil)
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	etag := rec.Header().Get("ETag")
	if etag == "" || rec.Code != http.StatusOK {
		t.Fatalf("code=%d etag=%q", rec.Code, etag)
	}

	req2 := httptest.NewRequest("GET", "/panel/ui/console.css", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	p.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified || rec2.Body.Len() != 0 {
		t.Errorf("条件请求 code=%d body=%d，want 304 + 空 body", rec2.Code, rec2.Body.Len())
	}

	// 未知资源 404；路径穿越被拒。
	for _, bad := range []string{"nope.css", "..%2Findex.html"} {
		r := httptest.NewRequest("GET", "/panel/ui/"+bad, nil)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: code=%d want 404", bad, w.Code)
		}
	}
}

// TestAcceptsEncoding q=0 视为拒绝该编码。
func TestAcceptsEncoding(t *testing.T) {
	cases := []struct {
		header, enc string
		want        bool
	}{
		{"gzip, deflate, br", "br", true},
		{"gzip", "br", false},
		{"br;q=0, gzip", "br", false},
		{"br;q=0.9", "br", true},
		{"", "gzip", false},
	}
	for _, c := range cases {
		if got := acceptsEncoding(c.header, c.enc); got != c.want {
			t.Errorf("acceptsEncoding(%q, %q)=%v want %v", c.header, c.enc, got, c.want)
		}
	}
}
