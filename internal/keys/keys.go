// Package keys manages client API keys. The master key in config.json still
// controls the panel and remains unrestricted; managed keys can be limited by
// expiry, quota, model, account group and WorkBuddy realm.
package keys

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	version             = 1
	maxKeys             = 50
	nameLimit           = 64
	noteLimit           = 300
	lastUsedFlushWindow = 30 * time.Second
	usageFlushWindow    = 10 * time.Second
)

var cst = time.FixedZone("CST", 8*60*60)

type Limits struct {
	Requests int64   `json:"requests,omitempty"`
	Tokens   int64   `json:"tokens,omitempty"`
	Credits  float64 `json:"credits,omitempty"`
}

type Usage struct {
	Requests int64   `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Credits  float64 `json:"credits"`
}

type Key struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Note           string    `json:"note,omitempty"`
	Value          string    `json:"value"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
	LastUsed       time.Time `json:"last_used,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
	DailyLimit     Limits    `json:"daily_limit"`
	TotalLimit     Limits    `json:"total_limit"`
	Models         []string  `json:"models,omitempty"`
	Groups         []string  `json:"groups,omitempty"`
	AllowedTargets []string  `json:"allowed_targets,omitempty"`
	DefaultTarget  string    `json:"default_target,omitempty"`
	Used           Usage     `json:"used"`
	Today          Usage     `json:"today"`
	Day            string    `json:"day,omitempty"`
}

type Input struct {
	Name           string    `json:"name"`
	Note           string    `json:"note"`
	Enabled        bool      `json:"enabled"`
	ExpiresAt      time.Time `json:"expires_at"`
	DailyLimit     Limits    `json:"daily_limit"`
	TotalLimit     Limits    `json:"total_limit"`
	Models         []string  `json:"models"`
	Groups         []string  `json:"groups"`
	AllowedTargets []string  `json:"allowed_targets"`
	DefaultTarget  string    `json:"default_target"`
}

type Denied struct {
	Status     int
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (d *Denied) Error() string {
	if d == nil {
		return ""
	}
	return d.Message
}

type file struct {
	Version int   `json:"version"`
	Keys    []Key `json:"keys"`
}

type Store struct {
	mu       sync.Mutex
	path     string
	keys     []Key
	dirty    bool
	lastSave time.Time
	now      func() time.Time
}

func New(path string) *Store {
	s := &Store{path: path, keys: []Key{}, now: time.Now, lastSave: time.Now()}
	s.load()
	return s
}

func (s *Store) Describe() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.keys) == 0 {
		return "0 枚（面板「Key 管理」可创建）"
	}
	enabled := 0
	for _, key := range s.keys {
		if key.Enabled {
			enabled++
		}
	}
	return fmt.Sprintf("%d 枚（启用 %d）", len(s.keys), enabled)
}

func (s *Store) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.keys)
}

func (s *Store) List() []Key {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Key, len(s.keys))
	copy(out, s.keys)
	for i := range out {
		out[i] = cloneKey(out[i])
	}
	return out
}

func (s *Store) Get(id string) (Key, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return Key{}, false
	}
	return cloneKey(s.keys[index]), true
}

func (s *Store) Verify(token string) (Key, bool) {
	key, denied := s.Authenticate(token)
	if denied != nil {
		return Key{}, false
	}
	return key, true
}

func (s *Store) Authenticate(token string) (Key, *Denied) {
	if strings.TrimSpace(token) == "" {
		return Key{}, &Denied{Status: 401, Code: "invalid_api_key", Message: "missing or invalid API key"}
	}
	digest := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	hit := -1
	for i := range s.keys {
		want := sha256.Sum256([]byte(s.keys[i].Value))
		if subtle.ConstantTimeCompare(digest[:], want[:]) == 1 && hit < 0 {
			hit = i
		}
	}
	if hit < 0 {
		return Key{}, &Denied{Status: 401, Code: "invalid_api_key", Message: "missing or invalid API key"}
	}
	key := &s.keys[hit]
	now := s.now()
	if denied := checkKeyIdentityLocked(key, now); denied != nil {
		return Key{}, denied
	}
	key.LastUsed = now
	s.markUsageDirtyLocked(now, lastUsedFlushWindow)
	return cloneKey(*key), nil
}

func (s *Store) Check(id string, now time.Time) *Denied {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return &Denied{Status: 401, Code: "key_deleted", Message: "API key was deleted"}
	}
	return checkKeyLocked(&s.keys[index], now)
}

func (s *Store) Admit(id string, now time.Time) *Denied {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return &Denied{Status: 401, Code: "key_deleted", Message: "API key was deleted"}
	}
	key := &s.keys[index]
	if denied := checkKeyLocked(key, now); denied != nil {
		return denied
	}
	key.Used.Requests++
	key.Today.Requests++
	key.LastUsed = now
	s.markUsageDirtyLocked(now, usageFlushWindow)
	return nil
}

func (s *Store) RefundRequest(id string, admittedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return
	}
	key := &s.keys[index]
	if key.Used.Requests > 0 {
		key.Used.Requests--
	}
	if dayKey(admittedAt) == key.Day && key.Today.Requests > 0 {
		key.Today.Requests--
	}
	s.markUsageDirtyLocked(s.now(), usageFlushWindow)
}

func (s *Store) Record(id string, tokens int64, credits float64, hasCredit bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return
	}
	now := s.now()
	key := &s.keys[index]
	ensureTodayLocked(key, now)
	if tokens > 0 {
		key.Used.Tokens += tokens
		key.Today.Tokens += tokens
	}
	if hasCredit && !math.IsNaN(credits) && !math.IsInf(credits, 0) && credits > 0 {
		key.Used.Credits = normalizeCredits(key.Used.Credits + credits)
		key.Today.Credits = normalizeCredits(key.Today.Credits + credits)
	}
	s.markUsageDirtyLocked(now, usageFlushWindow)
}

func (s *Store) Create(name string) (Key, error) {
	return s.CreateInput(Input{Name: name, Enabled: true})
}

func (s *Store) CreateInput(input Input) (Key, error) {
	input, err := normalizeInput(input)
	if err != nil {
		return Key{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.keys) >= maxKeys {
		return Key{}, fmt.Errorf("密钥数量已达上限 %d，请先删除不再使用的密钥", maxKeys)
	}
	idRaw := make([]byte, 8)
	valueRaw := make([]byte, 24)
	if _, err := rand.Read(idRaw); err != nil {
		return Key{}, fmt.Errorf("gen key id: %w", err)
	}
	if _, err := rand.Read(valueRaw); err != nil {
		return Key{}, fmt.Errorf("gen key value: %w", err)
	}
	now := s.now()
	key := Key{
		ID: hex.EncodeToString(idRaw), Name: input.Name, Note: input.Note,
		Value:   "sk-" + base64.RawURLEncoding.EncodeToString(valueRaw),
		Enabled: input.Enabled, CreatedAt: now, ExpiresAt: input.ExpiresAt,
		DailyLimit: input.DailyLimit, TotalLimit: input.TotalLimit,
		Models: input.Models, Groups: input.Groups,
		AllowedTargets: input.AllowedTargets, DefaultTarget: input.DefaultTarget,
		Day: dayKey(now),
	}
	s.keys = append([]Key{key}, s.keys...)
	s.persistLocked()
	return cloneKey(key), nil
}

func (s *Store) Update(id, name string, enabled bool) (Key, bool) {
	current, ok := s.Get(id)
	if !ok {
		return Key{}, false
	}
	input := InputFromKey(current)
	input.Name = name
	input.Enabled = enabled
	key, err := s.UpdateInput(id, input)
	return key, err == nil
}

func (s *Store) UpdateInput(id string, input Input) (Key, error) {
	input, err := normalizeInput(input)
	if err != nil {
		return Key{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return Key{}, os.ErrNotExist
	}
	key := &s.keys[index]
	key.Name = input.Name
	key.Note = input.Note
	key.Enabled = input.Enabled
	key.ExpiresAt = input.ExpiresAt
	key.DailyLimit = input.DailyLimit
	key.TotalLimit = input.TotalLimit
	key.Models = input.Models
	key.Groups = input.Groups
	key.AllowedTargets = input.AllowedTargets
	key.DefaultTarget = input.DefaultTarget
	s.persistLocked()
	return cloneKey(*key), nil
}

func (s *Store) Regenerate(id string) (Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return Key{}, os.ErrNotExist
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return Key{}, err
	}
	s.keys[index].Value = "sk-" + base64.RawURLEncoding.EncodeToString(raw)
	s.persistLocked()
	return cloneKey(s.keys[index]), nil
}

func (s *Store) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.indexLocked(id)
	if index < 0 {
		return false
	}
	s.keys = slices.Delete(s.keys, index, index+1)
	s.persistLocked()
	return true
}

func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		log.Printf("ERR: [keys] 落盘 %s 失败: %v", s.path, err)
		return err
	}
	return nil
}

func (k Key) AllowsModel(model string) bool {
	if len(k.Models) == 0 {
		return true
	}
	model = strings.ToLower(strings.TrimSpace(model))
	for _, pattern := range k.Models {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if wildcardMatch(pattern, model) {
			return true
		}
		if strings.HasPrefix(pattern, "global:") || strings.HasPrefix(pattern, "cn:") {
			if wildcardMatch(pattern[strings.IndexByte(pattern, ':')+1:], model) {
				return true
			}
		}
	}
	return false
}

func (k Key) AllowsTarget(target string) bool {
	if len(k.AllowedTargets) == 0 {
		return true
	}
	return slices.Contains(k.AllowedTargets, target)
}

func (k Key) Expired(now time.Time) bool {
	return !k.ExpiresAt.IsZero() && !now.Before(k.ExpiresAt)
}

func InputFromKey(key Key) Input {
	return Input{
		Name: key.Name, Note: key.Note, Enabled: key.Enabled, ExpiresAt: key.ExpiresAt,
		DailyLimit: key.DailyLimit, TotalLimit: key.TotalLimit,
		Models: slices.Clone(key.Models), Groups: slices.Clone(key.Groups),
		AllowedTargets: slices.Clone(key.AllowedTargets), DefaultTarget: key.DefaultTarget,
	}
}

func (s *Store) load() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("WARN: [keys] 读取 %s 失败（按空库继续）: %v", s.path, err)
		}
		return
	}
	var document file
	if err := json.Unmarshal(raw, &document); err != nil {
		log.Printf("WARN: [keys] 解析 %s 失败（按空库继续）: %v", s.path, err)
		return
	}
	seen := map[string]bool{}
	for _, key := range document.Keys {
		key.Name = cleanName(key.Name)
		if key.ID == "" || strings.TrimSpace(key.Value) == "" || seen[key.ID] {
			continue
		}
		seen[key.ID] = true
		s.keys = append(s.keys, normalizeLoadedKey(key))
	}
	s.lastSave = s.now()
}

func normalizeLoadedKey(key Key) Key {
	key.Models = normalizeList(key.Models, 100, 128)
	key.Groups = normalizeList(key.Groups, 50, 64)
	key.AllowedTargets = normalizeTargets(key.AllowedTargets)
	if !validTarget(key.DefaultTarget) || (len(key.AllowedTargets) > 0 && !slices.Contains(key.AllowedTargets, key.DefaultTarget)) {
		key.DefaultTarget = ""
	}
	key.Used = normalizeUsage(key.Used)
	key.Today = normalizeUsage(key.Today)
	return key
}

func normalizeInput(input Input) (Input, error) {
	input.Name = cleanName(input.Name)
	input.Note = cleanNote(input.Note)
	input.Models = normalizeList(input.Models, 100, 128)
	input.Groups = normalizeList(input.Groups, 50, 64)
	input.AllowedTargets = normalizeTargets(input.AllowedTargets)
	input.DefaultTarget = strings.TrimSpace(input.DefaultTarget)
	if !validTarget(input.DefaultTarget) {
		return Input{}, fmt.Errorf("default_target 仅支持 workbuddy:cn 或 workbuddy:global")
	}
	if input.DefaultTarget != "" && len(input.AllowedTargets) > 0 && !slices.Contains(input.AllowedTargets, input.DefaultTarget) {
		return Input{}, fmt.Errorf("default_target 必须包含在 allowed_targets 中")
	}
	for name, limits := range map[string]Limits{"daily_limit": input.DailyLimit, "total_limit": input.TotalLimit} {
		if limits.Requests < 0 || limits.Tokens < 0 || limits.Credits < 0 ||
			math.IsNaN(limits.Credits) || math.IsInf(limits.Credits, 0) {
			return Input{}, fmt.Errorf("%s 不能为负数", name)
		}
	}
	return input, nil
}

func checkKeyLocked(key *Key, now time.Time) *Denied {
	if denied := checkKeyIdentityLocked(key, now); denied != nil {
		return denied
	}
	if denied := quotaDenied(key.TotalLimit, key.Used, 0); denied != nil {
		denied.Code = "key_quota_exceeded"
		denied.Message = "API key total quota exceeded: " + denied.Message
		return denied
	}
	if denied := quotaDenied(key.DailyLimit, key.Today, retryAfterMidnight(now)); denied != nil {
		denied.Code = "key_quota_exceeded"
		denied.Message = "API key daily quota exceeded: " + denied.Message
		return denied
	}
	return nil
}

func checkKeyIdentityLocked(key *Key, now time.Time) *Denied {
	if !key.Enabled {
		return &Denied{Status: 401, Code: "key_disabled", Message: "API key is disabled"}
	}
	if key.Expired(now) {
		return &Denied{Status: 401, Code: "key_expired", Message: "API key has expired"}
	}
	ensureTodayLocked(key, now)
	return nil
}

func quotaDenied(limits Limits, used Usage, retryAfter time.Duration) *Denied {
	if limits.Requests > 0 && used.Requests >= limits.Requests {
		return &Denied{Status: 429, Message: "requests limit reached", RetryAfter: retryAfter}
	}
	if limits.Tokens > 0 && used.Tokens >= limits.Tokens {
		return &Denied{Status: 429, Message: "token limit reached", RetryAfter: retryAfter}
	}
	if limits.Credits > 0 && used.Credits >= limits.Credits {
		return &Denied{Status: 429, Message: "credit limit reached", RetryAfter: retryAfter}
	}
	return nil
}

func ensureTodayLocked(key *Key, now time.Time) {
	today := dayKey(now)
	if key.Day == today {
		return
	}
	key.Day = today
	key.Today = Usage{}
}

func (s *Store) markUsageDirtyLocked(now time.Time, window time.Duration) {
	s.dirty = true
	if now.Sub(s.lastSave) >= window {
		s.persistLocked()
	}
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		s.dirty = false
		return nil
	}
	raw, err := json.MarshalIndent(file{Version: version, Keys: s.keys}, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir keys dir: %w", err)
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.dirty = false
	s.lastSave = s.now()
	return nil
}

func (s *Store) persistLocked() {
	if err := s.saveLocked(); err != nil {
		log.Printf("ERR: [keys] 落盘 %s 失败（进程内已生效，重启会丢）: %v", s.path, err)
	}
}

func (s *Store) indexLocked(id string) int {
	for i := range s.keys {
		if s.keys[i].ID == id {
			return i
		}
	}
	return -1
}

func cloneKey(key Key) Key {
	key.Models = slices.Clone(key.Models)
	key.Groups = slices.Clone(key.Groups)
	key.AllowedTargets = slices.Clone(key.AllowedTargets)
	return key
}

func cleanName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "未命名"
	}
	runes := []rune(name)
	if len(runes) > nameLimit {
		name = string(runes[:nameLimit])
	}
	return name
}

func cleanNote(note string) string {
	runes := []rune(strings.TrimSpace(note))
	if len(runes) > noteLimit {
		runes = runes[:noteLimit]
	}
	return string(runes)
}

func normalizeList(values []string, maxItems, maxLen int) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || len([]rune(value)) > maxLen {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
		if len(out) == maxItems {
			break
		}
	}
	return out
}

func normalizeTargets(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if validTarget(value) && value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

func validTarget(value string) bool {
	return value == "" || value == "workbuddy:cn" || value == "workbuddy:global"
}

func normalizeUsage(usage Usage) Usage {
	if usage.Requests < 0 {
		usage.Requests = 0
	}
	if usage.Tokens < 0 {
		usage.Tokens = 0
	}
	usage.Credits = normalizeCredits(usage.Credits)
	return usage
}

func normalizeCredits(value float64) float64 {
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Round(value*1e6) / 1e6
}

func dayKey(now time.Time) string {
	return now.In(cst).Format("2006-01-02")
}

func retryAfterMidnight(now time.Time) time.Duration {
	local := now.In(cst)
	next := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, cst)
	return next.Sub(local)
}

func wildcardMatch(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")
	position := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		index := strings.Index(value[position:], part)
		if index < 0 {
			return false
		}
		if i == 0 && index != 0 {
			return false
		}
		position += index + len(part)
	}
	if !strings.HasSuffix(pattern, "*") && parts[len(parts)-1] != "" && position != len(value) {
		return false
	}
	return true
}
