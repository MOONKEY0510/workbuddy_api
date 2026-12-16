// report.go growth 域「对话活跃上报」接口：POST {billingBase}/v2/report。
// 照抄客户端 chat_request_send 事件形状（含 conversationId/mode/inputLength 等全字段，
// 勿用最小 3 字段，防上游后续加严）。事件必须带 userId（=账号 uid），缺失则服务端
// 200 但静默丢弃（实测见 REPORT-active-map.md §2）。
//
// 一条上报同时点亮 growth 连登 + 解锁 first_buddy 任务（领养前置）。
// 风控口径：每号每天 1 次即可（activity_hours 单时点），不做多时点高频上报。
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
)

// reportPath 活跃上报通道（实测）。
const reportPath = "/v2/report"
const eventReportDelay = 2000

func NewRequestID() string { return session.NewUUIDv7Hex() }

// billingJSON 发 billing 域（billingBase，codebuddy.cn）请求并解信封；body 为 nil 时不带请求体。
// 与 travel.go 的 growthJSON 对称（growth 域走 chatBase + BillingHeaders；billing 域走 billingBase）。
// report/checkin 等 billing 端点共用：请求头统一 BillingHeaders，信封与错误语义同 doJSON。
func (c *Client) billingJSON(a *auth.Auth, method, path string, body any) (json.RawMessage, error) {
	return c.billingDo(a, method, path, body, c.BillingHeaders, nil)
}

func (c *Client) billingDo(a *auth.Auth, method, path string, body any, headers func(*http.Request, *auth.Auth), extra []func(*http.Request)) (json.RawMessage, error) {
	var payload []byte
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = raw
	}
	timeout := c.HTTP.Timeout
	hc := c.HTTP
	if timeout <= 0 || timeout > 8*time.Second {
		cp := *c.HTTP
		cp.Timeout = 8 * time.Second
		hc = &cp
	}
	doOnce := func() (json.RawMessage, string, error) {
		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(context.Background(), method, c.billingBase(a)+path, bodyReader)
		if err != nil {
			return nil, "", err
		}
		headers(req, a)
		for _, add := range extra {
			add(req)
		}
		return c.doBillingHTTP(hc, req)
	}
	data, usedToken, err := doOnce()
	if err != nil && IsRefreshableError(err) {
		ok, rerr := c.RefreshAfter401(a, usedToken)
		if ok && rerr == nil {
			data, _, err = doOnce()
		} else if rerr != nil && (isSessionDead(rerr) || strings.Contains(rerr.Error(), "12153")) {
			return nil, rerr
		} else if rerr != nil {
			log.Printf("WARN: [upstream] billing %s refresh after 401: %v", path, rerr)
		}
	}
	return data, err
}

// doWith401Retry adds the same one-time refresh-and-replay behavior to
// non-billing WorkBuddy requests. The request builder must produce a fresh
// body reader for each attempt.
func (c *Client) doWith401Retry(a *auth.Auth, build func() (*http.Request, error)) (json.RawMessage, error) {
	doOnce := func() (json.RawMessage, string, error) {
		req, err := build()
		if err != nil {
			return nil, "", err
		}
		data, err := c.doJSON(req)
		return data, bearerToken(req), err
	}
	data, usedToken, err := doOnce()
	if err != nil && IsRefreshableError(err) && a != nil && a.RefreshTokenValue() != "" {
		ok, rerr := c.RefreshAfter401(a, usedToken)
		if ok && rerr == nil {
			data, _, err = doOnce()
		} else if rerr != nil && (isSessionDead(rerr) || strings.Contains(rerr.Error(), "12153")) {
			return nil, rerr
		}
	}
	return data, err
}

func (c *Client) doBillingHTTP(hc *http.Client, req *http.Request) (json.RawMessage, string, error) {
	resp, err := doDecoded(hc, req)
	if err != nil {
		return nil, bearerToken(req), err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, bearerToken(req), err
	}
	if resp.StatusCode >= 400 {
		return nil, bearerToken(req), &Error{Kind: Classify(resp.StatusCode, string(raw)), Status: resp.StatusCode, Msg: truncate(string(raw), 200)}
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, bearerToken(req), err
	}
	if env.Code != 0 {
		kind := Classify(resp.StatusCode, env.Msg)
		if kind == ErrNone {
			kind = ErrClient
		}
		return nil, bearerToken(req), &Error{Kind: kind, Status: resp.StatusCode, Msg: env.Msg}
	}
	return env.Data, bearerToken(req), nil
}

func IsRefreshableError(err error) bool {
	var ue *Error
	return errors.As(err, &ue) && ue.Status == http.StatusUnauthorized && ue.Kind != ErrSessionDead
}

func (c *Client) authServiceHeaders(req *http.Request, a *auth.Auth) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", acceptEncodingAxios)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", session.NewUUIDv7Hex())
	switch {
	case c != nil && c.UserAgent != "":
		req.Header.Set("User-Agent", c.UserAgent)
	case c.attributionClientName() != "SaaS":
		req.Header.Set("User-Agent", "axios/1.16.1")
	}
	if at := a.AccessTokenValue(); at != "" {
		req.Header.Set("Authorization", "Bearer "+at)
	}
	req.Header.Set("X-User-Id", a.UID)
	if a.IsEnterprise() {
		req.Header.Set("X-Enterprise-Id", a.EnterpriseID)
		req.Header.Set("X-Tenant-Id", a.EnterpriseID)
	}
	if d := chatDomain(a); d != "" {
		req.Header.Set("X-Domain", d)
	}
	c.injectClientIdentity(req, a)
}

func (c *Client) authServiceJSON(a *auth.Auth, method, path string, body any, extra ...func(*http.Request)) (json.RawMessage, error) {
	return c.billingDo(a, method, path, body, c.authServiceHeaders, extra)
}

func withBillingLanguage(a *auth.Auth) func(*http.Request) {
	return func(req *http.Request) {
		if a != nil && a.IsGlobal() {
			req.Header.Set("Accept-Language", "en")
		} else {
			req.Header.Set("Accept-Language", "zh")
		}
	}
}

func (c *Client) withDeviceToken(a *auth.Auth) func(*http.Request) {
	return func(req *http.Request) { c.injectDeviceToken(req, a) }
}

// billingMeterJSON 仅对 /billing/meter 族端点（get-user-resource / daily-checkin）
// 按 realm 走双路径 fallback：global 先无 /v2 前缀，ErrNotFound 时二次换有 /v2 前缀
// （上游新旧路径分叉）；cn 单路径（有 /v2）现状不变。仅 global realm 才有多路径。
func (c *Client) billingMeterJSON(a *auth.Auth, paths []string, method string, body any) (json.RawMessage, error) {
	return c.billingMeterJSONWithHeaders(a, paths, method, body, func(a *auth.Auth, method, path string, body any, _ ...func(*http.Request)) (json.RawMessage, error) {
		return c.billingJSON(a, method, path, body)
	})
}

func (c *Client) billingMeterJSONWithHeaders(a *auth.Auth, paths []string, method string, body any, call func(*auth.Auth, string, string, any, ...func(*http.Request)) (json.RawMessage, error), extra ...func(*http.Request)) (json.RawMessage, error) {
	var lastErr error
	for i, path := range paths {
		data, err := call(a, method, path, body, extra...)
		if err == nil {
			return data, nil
		}
		lastErr = err
		// 仅 404 换路径（路径不存在才值得 fallback）；其他错误直接返回。
		var ue *Error
		if !errors.As(err, &ue) || ue.Kind != ErrNotFound || i == len(paths)-1 {
			return nil, err
		}
	}
	return nil, lastErr
}

// chatRequestEvent 客户端 chat_request_send 事件完整形状（与 probe_active.py chat_event 对齐）。
// userId 为必填字段（= a.UID）；conversationId 由调用方生成，无需真实会话。
type chatRequestEvent struct {
	EventCode             string `json:"eventCode"`
	Timestamp             int64  `json:"timestamp"`
	ReportDelay           int    `json:"reportDelay"`
	Mode                  string `json:"mode"`
	ConversationID        string `json:"conversationId"`
	RequestID             string `json:"requestId"`
	InputLength           int    `json:"inputLength"`
	RequestModelID        string `json:"requestModelId"`
	RequestModelName      string `json:"requestModelName"`
	IsPlan                bool   `json:"isPlan"`
	IsAutoExecuteTerminal bool   `json:"isAutoExecuteTerminal"`
	IsAutoModify          bool   `json:"isAutoModify"`
	CodebaseEnable        bool   `json:"codebaseEnable"`
	MaxToken              int    `json:"maxToken"`
	MaxSteps              int    `json:"maxSteps"`
	Temperature           int    `json:"temperature"`
	MaxRetries            int    `json:"maxRetries"`
	MentionContexts       []any  `json:"mentionContexts"`
	KnowledgeID           []any  `json:"knowledgeId"`
	KnowledgeName         []any  `json:"knowledgeName"`
	CodebaseID            string `json:"codebaseId"`
	MentionContextCount   int    `json:"mentionContextCount"`
	Command               string `json:"command"`
	ExpertID              string `json:"expertId"`
	RecommendID           string `json:"recommendId"`
	SkillID               string `json:"skillId"`
	SkillCount            int    `json:"skillCount"`
	TotalCount            int    `json:"totalCount"`
	FileURI               string `json:"fileUri"`
	PresentAt             int64  `json:"presentAt"`
	TraceID               string `json:"traceId"`
	RootRequestID         string `json:"rootRequestId"`
	ParentConversationID  string `json:"parentConversationId"`
	AgentName             string `json:"agentName"`
	AgentType             string `json:"agentType"`
	UserID                string `json:"userId"`
}

// ReportChatActivity 向上游发送一条对话活跃上报（chat_request_send）。
// conversationID 由调用方生成（如 wb2api-<ms>），无需真实会话——服务端不校验一致性。
// requestID 为本轮请求独立标识（多轮同会话上报时各条不同）；空时回落 conversationID。
// 错误语义与 doJSON 一致：HTTP 非 2xx / 业务 code != 0 → *Error。
func (c *Client) ReportChatActivity(a *auth.Auth, conversationID, requestID string) error {
	return c.ReportChatActivityModel(a, conversationID, requestID, "deepseek-v4-flash", "DeepSeek V4 Flash")
}

// ReportChatActivityModel 同上，但可指定上报携带的模型：供「体验某模型」类任务
// 对齐实际模型（如 Model_chat_GLM5.2 需 requestModelId=glm-5.2 与独立 requestID）。
func (c *Client) ReportChatActivityModel(a *auth.Auth, conversationID, requestID, modelID, modelName string) error {
	if requestID == "" {
		requestID = NewRequestID()
	}
	if modelID == "" {
		modelID = "deepseek-v4-flash"
	}
	if modelName == "" {
		modelName = modelID
	}
	fp := c.eventFingerprint(a, cliSessionID(a))
	now, _ := fp["timestamp"].(int64)
	ev := chatRequestEvent{
		EventCode:             "chat_request_send",
		Timestamp:             now,
		ReportDelay:           eventReportDelay,
		Mode:                  "craft",
		ConversationID:        conversationID,
		RequestID:             requestID,
		InputLength:           12,
		RequestModelID:        modelID,
		RequestModelName:      modelName,
		IsPlan:                false,
		IsAutoExecuteTerminal: false,
		IsAutoModify:          false,
		CodebaseEnable:        false,
		MaxToken:              0,
		MaxSteps:              0,
		Temperature:           0,
		MaxRetries:            0,
		MentionContexts:       []any{},
		KnowledgeID:           []any{},
		KnowledgeName:         []any{},
		CodebaseID:            "",
		MentionContextCount:   0,
		Command:               "",
		ExpertID:              "",
		RecommendID:           "",
		SkillID:               "",
		SkillCount:            0,
		TotalCount:            0,
		FileURI:               "",
		PresentAt:             now,
		TraceID:               "",
		RootRequestID:         requestID,
		ParentConversationID:  conversationID,
		AgentName:             "default",
		AgentType:             "conversation",
		UserID:                a.UID,
	}
	raw, err := json.Marshal([]chatRequestEvent{ev})
	if err != nil {
		return err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		for k, v := range fp {
			if _, exists := obj[k]; !exists {
				obj[k] = v
			}
		}
		raw, err = json.Marshal([]map[string]any{obj})
	}
	if err != nil {
		return err
	}
	_, err = c.billingJSON(a, http.MethodPost, reportPath, json.RawMessage(raw))
	return err
}
