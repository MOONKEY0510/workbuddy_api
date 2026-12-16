package panel

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// roundTripFunc 测试用 RoundTripper：把请求交给 fn，由 fn 直接返回响应。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestDoJSONRealmTraceNilBodyDoesNotPanic 无请求体（body=nil）不得 panic。
//
// 背景（2026-12-16 线上）：doJSONRealmTrace 曾无条件执行 req.Body = io.NopCloser(body)，
// 当 body 为 nil（login poll 的两次 GET 调用）时得到 nil-body 的 nopCloser；
// Go 的 transferWriter.probeRequestBody 判定 Body != nil 后调用 Read，
// 对 nopCloser 的 nil io.Reader 解引用 → SIGSEGV 进程崩溃（重启 4 次）。
func TestDoJSONRealmTraceNilBodyDoesNotPanic(t *testing.T) {
	old := loginHTTP.Transport
	loginHTTP.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Body != nil {
			// 有 body 时至少能读（不能是 nil io.Reader 的 nopCloser）
			if _, err := io.ReadAll(req.Body); err != nil {
				t.Errorf("read req.Body: %v", err)
			}
		}
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"msg":"","data":{"ok":true}}`)),
			Request:    req,
		}, nil
	})
	defer func() { loginHTTP.Transport = old }()

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("nil body 触发 panic: %v", r)
		}
	}()
	data, status, err := doJSONRealmTrace(http.MethodGet, "https://example.invalid/x", "", nil, "https://example.invalid", "cn", [32]byte{})
	if err != nil {
		t.Fatalf("nil body 请求不应报错: %v (status=%d)", err, status)
	}
	if !strings.Contains(string(data), `"ok":true`) {
		t.Errorf("响应数据不符: %s", data)
	}
}
