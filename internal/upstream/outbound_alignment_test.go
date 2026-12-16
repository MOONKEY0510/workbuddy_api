package upstream

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

func TestChatHeadersMatchOfficialDesktopFingerprint(t *testing.T) {
	a := &auth.Auth{UID: "u1", AccessToken: "at", Domain: "www.workbuddy.cn"}
	req, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/chat/completions", nil)
	c := &Client{}
	c.ChatHeaders(req, a, "", ChatMeta{ConversationID: "conv", ConversationRequestID: "0123456789abcdef0123456789abcdef", MessageID: "11111111111111111111111111111111"})
	want := map[string]string{
		"User-Agent": "WorkBuddy/5.13.1 WorkBuddy/5.13.1 CLI/2.185.0",
		"X-Product":  "SaaS", "X-Agent-Core": "agent-cli", "X-Agent-Purpose": "conversation",
		"X-IDE-Name": "WorkBuddy", "X-IDE-Type": "WorkBuddy", "X-IDE-Version": "5.13.1",
		"X-Client-Version": "5.13.1", "X-Client-Platform": "macos", "X-Client-Product": "WorkBuddy",
		"X-Stainless-Package-Version": "7.39.0", "X-Stainless-Timeout": "1200", "X-Stainless-Runtime-Version": "v22.21.1",
		"X-Conversation-Request-ID": "0123456789abcdef0123456789abcdef",
		"X-Conversation-Message-ID": "11111111111111111111111111111111",
		"X-Request-ID":              "11111111111111111111111111111111",
		"Accept-Encoding":           "gzip, compress, deflate, br", "Accept": "application/json",
	}
	for k, v := range want {
		if got := req.Header.Get(k); got != v {
			t.Errorf("%s=%q want %q", k, got, v)
		}
	}
	if req.Header.Get("X-Root-Request-ID") != "" {
		t.Error("main conversation must not send X-Root-Request-ID")
	}
	if !strings.HasPrefix(req.Header.Get("traceparent"), "00-0123456789abcdef0123456789abcdef-") {
		t.Errorf("traceparent=%q", req.Header.Get("traceparent"))
	}
	if !strings.HasPrefix(req.Header.Get("b3"), "0123456789abcdef0123456789abcdef-") {
		t.Errorf("b3=%q", req.Header.Get("b3"))
	}
}

func TestChatHeadersGlobalFingerprint(t *testing.T) {
	a := &auth.Auth{UID: "u1", AccessToken: "at"}
	_, _ = auth.BackfillRealmFor(a, "global")
	req, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.ai/v2/chat/completions", nil)
	(&Client{}).ChatHeaders(req, a, "", ChatMeta{})
	if got := req.Header.Get("User-Agent"); got != "WorkBuddy/5.12.4 workbuddy-ai/5.12.4 CLI/2.181.0" {
		t.Errorf("UA=%q", got)
	}
	if req.Header.Get("X-Agent-Core") != "" || req.Header.Get("X-Domain") != "www.workbuddy.ai" {
		t.Errorf("global headers wrong: core=%q domain=%q", req.Header.Get("X-Agent-Core"), req.Header.Get("X-Domain"))
	}
}

func TestBillingAndRefreshUseSeparateOfficialShapes(t *testing.T) {
	a := &auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", Domain: "www.workbuddy.cn"}
	req, _ := http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/report", nil)
	(&Client{}).BillingHeaders(req, a)
	if req.Header.Get("User-Agent") != "WorkBuddy/5.13.1 WorkBuddy/5.13.1 CLI/2.185.0" || req.Header.Get("X-Requested-With") != "XMLHttpRequest" {
		t.Errorf("billing UA=%q", req.Header.Get("User-Agent"))
	}
	req, _ = http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/plugin/auth/token/refresh", nil)
	(&Client{}).RefreshHeaders(req, a)
	if req.Header.Get("X-Refresh-Token") != "rt" || req.Header.Get("X-Auth-Refresh-Source") != "plugin" {
		t.Errorf("refresh headers wrong")
	}
	req, _ = http.NewRequest(http.MethodPost, "https://www.workbuddy.cn/v2/billing/meter/get-user-resource", nil)
	(&Client{}).authServiceHeaders(req, a)
	if req.Header.Get("User-Agent") != "axios/1.16.1" || req.Header.Get("X-Requested-With") != "" {
		t.Errorf("auth service headers wrong")
	}
}

func TestCompressedChatResponseIsDecoded(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte("data: [DONE]\n\n"))
	_ = zw.Close()
	rc, status, _, err := (&Client{
		ChatHTTP: &http.Client{Transport: rtFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}, "Content-Encoding": []string{"gzip"}}, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
		})},
		ChatBaseCN: "https://www.workbuddy.cn",
	}).ChatStream(&auth.Auth{AccessToken: "at", UID: "u1"}, []byte(`{"model":"glm-5.2","messages":[]}`), "", ChatMeta{})
	if err != nil || status != 200 || rc == nil {
		t.Fatalf("status=%d err=%v", status, err)
	}
	body, _ := io.ReadAll(rc)
	if string(body) != "data: [DONE]\n\n" {
		t.Fatalf("decoded body=%q", body)
	}
	rc.Close()
}

func TestTLSMimicToggleInstallsDialer(t *testing.T) {
	SetTLSMimic(true)
	t.Cleanup(func() { SetTLSMimic(true) })
	tr := newTransport()
	if tr.DialTLSContext == nil {
		t.Fatal("DialTLSContext must remain installed for runtime toggle")
	}
	SetTLSMimic(false)
	if TLSMimicEnabled() {
		t.Fatal("TLS toggle did not switch off")
	}
	_ = time.Second
}

func TestTLSMimicHandshake(t *testing.T) {
	SetTLSMimic(true)
	t.Cleanup(func() { SetTLSMimic(true) })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	tr := newTransport()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}}
	hc := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	resp, err := hc.Get(srv.URL)
	if err != nil {
		t.Fatalf("uTLS handshake: %v", err)
	}
	resp.Body.Close()
	SetTLSMimic(false)
	resp, err = hc.Get(srv.URL)
	if err != nil {
		t.Fatalf("standard TLS handshake: %v", err)
	}
	resp.Body.Close()
}
