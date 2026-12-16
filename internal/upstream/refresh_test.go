package upstream

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

func TestRefreshAfter401SingleFlightAndReplay(t *testing.T) {
	var refreshCalls atomic.Int32
	var mu sync.Mutex
	seen := []string{}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Path+":"+r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path == "/v2/plugin/auth/token/refresh" {
			refreshCalls.Add(1)
			time.Sleep(20 * time.Millisecond)
			return jsonResp(200, `{"code":0,"data":{"accessToken":"newat","refreshToken":"newrt","expiresIn":3600}}`), nil
		}
		if r.URL.Path == "/v2/plugin/account" {
			return jsonResp(200, `{"code":0,"data":{"uid":"u1","nickname":"n"}}`), nil
		}
		if r.Header.Get("Authorization") == "Bearer at" {
			return jsonResp(401, `{"code":401,"msg":"expired"}`), nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(stringsReader("data: [DONE]\n\n"))}, nil
	})
	a := &auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rc, status, _, err := c.ChatStream(a, []byte(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`), "", ChatMeta{ConversationRequestID: "0123456789abcdef0123456789abcdef"})
			if err != nil || status != 200 {
				t.Errorf("chat status=%d err=%v", status, err)
			}
			if rc != nil {
				rc.Close()
			}
		}()
	}
	wg.Wait()
	if refreshCalls.Load() != 1 {
		t.Fatalf("refresh calls=%d want 1", refreshCalls.Load())
	}
	if a.AccessTokenValue() != "newat" || a.RefreshTokenValue() != "newrt" {
		t.Fatalf("tokens not updated")
	}
}

func TestRefreshPersistsRotatedTokensWithoutDeadlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workbuddy-u1.json")
	if err := os.WriteFile(path, []byte(`{"accessToken":"old","refreshToken":"oldrt","uid":"u1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/plugin/auth/token/refresh" {
			return jsonResp(200, `{"code":0,"data":{"accessToken":"new","refreshToken":"newrt","expiresIn":3600}}`), nil
		}
		return jsonResp(200, `{"code":0,"data":{"uid":"u1","nickname":"Ren"}}`), nil
	})
	a := &auth.Auth{UID: "u1", AccessToken: "old", RefreshToken: "oldrt", ExpiresAt: 1, FilePath: path}
	done := make(chan error, 1)
	go func() { done <- c.RefreshToken(a) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshToken deadlocked")
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "newrt") || !strings.Contains(string(raw), "new") {
		t.Fatalf("rotated tokens not persisted: %s err=%v", raw, err)
	}
}

func stringsReader(s string) io.Reader { return &stringReader{s: s} }

type stringReader struct {
	s string
	n int
}

func (r *stringReader) Read(p []byte) (int, error) {
	if r.n >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.n:])
	r.n += n
	return n, nil
}
