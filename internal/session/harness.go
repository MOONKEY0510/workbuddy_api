package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

func init() {
	// A zero-value tracker is usable in tests and custom callers.
	if convIDs.m == nil {
		convIDs.m = map[string]convRecord{}
	}
	if convIDs.now == nil {
		convIDs.now = time.Now
	}
}

type HarnessStep struct {
	Index             int
	PreviousMessageID string
}

// Conversation is a content-derived conversation identity used only when the
// caller did not supply conversation_id.
type Conversation struct {
	Opener   string
	Seed     string
	Messages int
}

type convRecord struct {
	id      string
	last    time.Time
	claimed bool
}

type convStore struct {
	mu  sync.Mutex
	m   map[string]convRecord
	now func() time.Time
}

const (
	convIDTTL = 7 * 24 * time.Hour
	convIDMax = 20000
)

var convIDs = &convStore{m: map[string]convRecord{}, now: time.Now}

func (s *convStore) id(uid string, c Conversation) string {
	if c.Opener == "" {
		return NewUUIDv7()
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]convRecord{}
	}
	openKey := "open\x00" + c.Opener
	if c.Seed == "" {
		if r, ok := s.m[openKey]; ok && !r.claimed && now.Sub(r.last) < convIDTTL {
			r.last = now
			s.m[openKey] = r
			return r.id
		}
		id := NewUUIDv7()
		s.putLocked(openKey, convRecord{id: id, last: now}, now)
		return id
	}
	convKey := "conv\x00" + c.Seed
	if r, ok := s.m[convKey]; ok && now.Sub(r.last) < convIDTTL {
		r.last = now
		s.m[convKey] = r
		return r.id
	}
	id := NewUUIDv7()
	if r, ok := s.m[openKey]; ok && !r.claimed && now.Sub(r.last) < convIDTTL {
		r.claimed, r.last = true, now
		s.m[openKey] = r
		id = r.id
	}
	s.putLocked(convKey, convRecord{id: id, last: now}, now)
	return id
}

func (s *convStore) putLocked(key string, r convRecord, now time.Time) {
	if len(s.m) >= convIDMax {
		for k, v := range s.m {
			if now.Sub(v.last) >= convIDTTL {
				delete(s.m, k)
			}
		}
		for len(s.m) >= convIDMax {
			var oldest string
			var oldestAt time.Time
			for k, v := range s.m {
				if oldest == "" || v.last.Before(oldestAt) {
					oldest, oldestAt = k, v.last
				}
			}
			delete(s.m, oldest)
		}
	}
	s.m[key] = r
}

// OutboundConversationID keeps one conversation ID across account rotation and
// across turns when the caller omitted conversation_id.
func OutboundConversationID(uid string, c Conversation) string { return convIDs.id(uid, c) }

type harnessState struct {
	MessageID, Previous, Fingerprint, ConversationID string
	Step                                             int
}

// HarnessTracker tracks the current model step per conversation turn.
// A retry with identical history reuses its identifiers; a new tool result advances stepIndex.
type HarnessTracker struct {
	mu     sync.Mutex
	states map[string]*harnessState
	max    int
	now    func() time.Time
	ttl    time.Duration
}

func NewHarnessTracker() *HarnessTracker {
	return &HarnessTracker{states: map[string]*harnessState{}, max: 50000, ttl: 2 * time.Hour, now: time.Now}
}

func (t *HarnessTracker) evictLocked() {
	limit := t.max
	if limit <= 0 {
		limit = 50000
	}
	if len(t.states) < limit {
		return
	}
	// Map iteration is intentionally used here: eviction is only a bounded-memory
	// safety valve, and dropping a random subset keeps normal request latency O(1).
	for key := range t.states {
		delete(t.states, key)
		if len(t.states) <= limit*9/10 {
			break
		}
	}
}

func (t *HarnessTracker) Reserve(key string, body []byte) (HarnessStep, string, string) {
	var obj struct {
		Messages []any `json:"messages"`
	}
	_ = json.Unmarshal(body, &obj)
	prefix := []any{}
	if len(obj.Messages) > 1 {
		prefix = obj.Messages[:len(obj.Messages)-1]
	}
	raw, _ := json.Marshal(prefix)
	h := sha256.Sum256(raw)
	fp := hex.EncodeToString(h[:])
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = map[string]*harnessState{}
	}
	s := t.states[key]
	if s == nil {
		t.evictLocked()
		s = &harnessState{MessageID: NewUUIDv7Hex(), ConversationID: NewUUIDv7()}
		t.states[key] = s
	}
	if s.Fingerprint != fp {
		if s.Fingerprint != "" {
			s.Previous, s.MessageID = s.MessageID, NewUUIDv7Hex()
			s.Step++
		}
		s.Fingerprint = fp
	}
	step := HarnessStep{Index: s.Step}
	if s.Previous != "" {
		step.PreviousMessageID = s.Previous
	}
	return step, s.MessageID, s.ConversationID
}
func (t *HarnessTracker) Reset() { t.mu.Lock(); t.states = map[string]*harnessState{}; t.mu.Unlock() }

// Peek returns the current step without advancing it. Retries and failover
// attempts therefore reuse the same message id and step index.
func (t *HarnessTracker) Peek(key string) HarnessStep {
	if t == nil || key == "" {
		return HarnessStep{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.states[key]
	if s == nil {
		return HarnessStep{}
	}
	step := HarnessStep{Index: s.Step}
	if s.Previous != "" {
		step.PreviousMessageID = s.Previous
	}
	return step
}

// Commit advances a turn only after a successful model response. Repeating
// the same message id is idempotent.
func (t *HarnessTracker) Commit(key, messageID string) {
	if t == nil || key == "" || messageID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.states[key]
	if s == nil {
		s = &harnessState{MessageID: messageID, ConversationID: NewUUIDv7()}
		t.states[key] = s
	}
	if s.MessageID == messageID {
		return
	}
	s.Previous, s.MessageID = s.MessageID, messageID
	s.Step++
}

func NewUUIDv7() string {
	ms := time.Now().UnixMilli()
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	for i := 0; i < 6; i++ {
		b[i] = byte(ms >> uint(40-8*i))
	}
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func NewUUIDv7Hex() string {
	return strings.ReplaceAll(NewUUIDv7(), "-", "")
}
