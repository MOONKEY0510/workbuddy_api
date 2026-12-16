package pool

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const MaxPriority = 99

var (
	ErrGroupNotFound = errors.New("group not found")
	ErrGroupName     = errors.New("group name is required")
)

// BlockedModel is a model name or wildcard that this account must not receive.
type BlockedModel struct {
	Model  string    `json:"model"`
	Reason string    `json:"reason,omitempty"`
	Auto   bool      `json:"auto,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

// Group is an account group used for scheduling and client-key scoping.
type Group struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Note          string    `json:"note,omitempty"`
	BlockedModels []string  `json:"blocked_models,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type GroupView struct {
	Group
	Accounts int `json:"accounts"`
}

func (p *Pool) Groups() []GroupView {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]GroupView, 0, len(p.groups))
	for _, group := range p.groups {
		count := 0
		for _, entry := range p.byUID {
			if slices.Contains(entry.groups, group.ID) {
				count++
			}
		}
		out = append(out, GroupView{Group: cloneGroup(group), Accounts: count})
	}
	return out
}

func (p *Pool) GroupExists(id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.groupIndexLocked(id) >= 0
}

func (p *Pool) CreateGroup(name, note string, blocked []string) (Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, ErrGroupName
	}
	group := Group{
		ID: newGroupID(), Name: cleanGroupName(name), Note: cleanGroupNote(note),
		BlockedModels: normalizePatterns(blocked), CreatedAt: time.Now(),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, existing := range p.groups {
		if strings.EqualFold(existing.Name, group.Name) {
			return Group{}, fmt.Errorf("group %q already exists", group.Name)
		}
	}
	p.groups = append(p.groups, group)
	p.dirty.Store(true)
	return cloneGroup(group), nil
}

func (p *Pool) UpdateGroup(id, name, note string, blocked []string) (Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Group{}, ErrGroupName
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	index := p.groupIndexLocked(id)
	if index < 0 {
		return Group{}, ErrGroupNotFound
	}
	cleanName := cleanGroupName(name)
	for i, existing := range p.groups {
		if i != index && strings.EqualFold(existing.Name, cleanName) {
			return Group{}, fmt.Errorf("group %q already exists", cleanName)
		}
	}
	p.groups[index].Name = cleanName
	p.groups[index].Note = cleanGroupNote(note)
	p.groups[index].BlockedModels = normalizePatterns(blocked)
	p.dirty.Store(true)
	return cloneGroup(p.groups[index]), nil
}

func (p *Pool) DeleteGroup(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := p.groupIndexLocked(id)
	if index < 0 {
		return false
	}
	p.groups = slices.Delete(p.groups, index, index+1)
	for _, entry := range p.byUID {
		entry.groups = slices.DeleteFunc(entry.groups, func(groupID string) bool { return groupID == id })
	}
	p.dirty.Store(true)
	return true
}

func (p *Pool) SetPaused(uid string, paused bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	if entry.paused != paused {
		entry.paused = paused
		p.dirty.Store(true)
	}
	return true
}

func (p *Pool) SetPriority(uid string, priority int) bool {
	if priority < 0 || priority > MaxPriority {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	if entry.priority != priority {
		entry.priority = priority
		p.dirty.Store(true)
	}
	return true
}

func (p *Pool) SetAccountGroups(uid string, ids []string) error {
	ids = normalizeStrings(ids)
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return errors.New("account not found")
	}
	for _, id := range ids {
		if p.groupIndexLocked(id) < 0 {
			return ErrGroupNotFound
		}
	}
	entry.groups = ids
	p.dirty.Store(true)
	return nil
}

func (p *Pool) SetBlockedModels(uid string, models []string) bool {
	models = normalizePatterns(models)
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	next := make([]BlockedModel, 0, len(models))
	for _, model := range models {
		existing, found := findBlocked(entry.blockedModels, model)
		if found {
			next = append(next, existing)
		} else {
			next = append(next, BlockedModel{Model: model, At: time.Now()})
		}
	}
	entry.blockedModels = next
	p.dirty.Store(true)
	return true
}

func (p *Pool) AddBlockedModels(uid string, models []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	for _, model := range normalizePatterns(models) {
		if _, found := findBlocked(entry.blockedModels, model); !found {
			entry.blockedModels = append(entry.blockedModels, BlockedModel{Model: model, At: time.Now()})
		}
	}
	p.dirty.Store(true)
	return true
}

func (p *Pool) RemoveBlockedModels(uid string, models []string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	remove := normalizePatterns(models)
	entry.blockedModels = slices.DeleteFunc(entry.blockedModels, func(item BlockedModel) bool {
		for _, pattern := range remove {
			if strings.EqualFold(item.Model, pattern) {
				return true
			}
		}
		return false
	})
	p.dirty.Store(true)
	return true
}

func (p *Pool) AddAutoBlockedModel(uid, model, reason string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return
	}
	for i := range entry.blockedModels {
		if strings.EqualFold(entry.blockedModels[i].Model, model) {
			entry.blockedModels[i].Auto = true
			entry.blockedModels[i].Reason = reason
			entry.blockedModels[i].At = time.Now()
			p.dirty.Store(true)
			return
		}
	}
	entry.blockedModels = append(entry.blockedModels, BlockedModel{
		Model: model, Reason: reason, Auto: true, At: time.Now(),
	})
	p.dirty.Store(true)
}

func (p *Pool) ClearAutoBlockedModel(uid, model string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return
	}
	before := len(entry.blockedModels)
	entry.blockedModels = slices.DeleteFunc(entry.blockedModels, func(item BlockedModel) bool {
		return item.Auto && strings.EqualFold(item.Model, model)
	})
	if len(entry.blockedModels) != before {
		p.dirty.Store(true)
	}
}

func (p *Pool) UIDsOutsideGroups(groupIDs []string) map[string]bool {
	groupIDs = normalizeStrings(groupIDs)
	out := map[string]bool{}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(groupIDs) == 0 {
		return out
	}
	for uid, entry := range p.byUID {
		allowed := false
		for _, groupID := range entry.groups {
			if slices.Contains(groupIDs, groupID) {
				allowed = true
				break
			}
		}
		if !allowed {
			out[uid] = true
		}
	}
	return out
}

func (p *Pool) AccountInGroups(uid string, groupIDs []string) bool {
	groupIDs = normalizeStrings(groupIDs)
	if len(groupIDs) == 0 {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	entry, ok := p.byUID[uid]
	if !ok {
		return false
	}
	for _, groupID := range entry.groups {
		if slices.Contains(groupIDs, groupID) {
			return true
		}
	}
	return false
}

func (p *Pool) CountsDetailedWithPaused() (total, healthy, cooling, disabled, paused, inFlightFull int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	now := time.Now()
	for _, entry := range p.byUID {
		total++
		switch {
		case entry.disabled:
			disabled++
		case entry.paused:
			paused++
		case !entry.healthy(now):
			cooling++
		default:
			healthy++
			if p.inFlightFull(entry) {
				inFlightFull++
			}
		}
	}
	return
}

func (p *Pool) topPriorityLocked(entries []*entry) []*entry {
	if len(entries) < 2 {
		return entries
	}
	best := entries[0].priority
	for _, entry := range entries[1:] {
		if entry.priority < best {
			best = entry.priority
		}
	}
	return slices.DeleteFunc(entries, func(entry *entry) bool { return entry.priority != best })
}

func (p *Pool) sortUIDsByPriorityLocked(uids []string) {
	slices.SortFunc(uids, func(a, b string) int {
		left, right := p.byUID[a], p.byUID[b]
		if left != nil && right != nil && left.priority != right.priority {
			if left.priority < right.priority {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
}

func (p *Pool) modelBlockedLocked(entry *entry, model string) bool {
	if strings.TrimSpace(model) == "" {
		return false
	}
	for _, item := range entry.blockedModels {
		if modelPatternMatch(item.Model, model) {
			return true
		}
	}
	for _, groupID := range entry.groups {
		index := p.groupIndexLocked(groupID)
		if index < 0 {
			continue
		}
		for _, pattern := range p.groups[index].BlockedModels {
			if modelPatternMatch(pattern, model) {
				return true
			}
		}
	}
	return false
}

func (p *Pool) groupIndexLocked(id string) int {
	return slices.IndexFunc(p.groups, func(group Group) bool { return group.ID == id })
}

func modelPatternMatch(pattern, model string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	model = strings.ToLower(strings.TrimSpace(model))
	if pattern == "" || pattern == "*" {
		return pattern == "*"
	}
	parts := strings.Split(pattern, "*")
	position := 0
	for i, part := range parts {
		if part == "" {
			continue
		}
		index := strings.Index(model[position:], part)
		if index < 0 {
			return false
		}
		if i == 0 && index != 0 {
			return false
		}
		position += index + len(part)
	}
	if !strings.HasSuffix(pattern, "*") && parts[len(parts)-1] != "" && position != len(model) {
		return false
	}
	return true
}

func normalizePatterns(values []string) []string {
	out := normalizeStrings(values)
	out = slices.DeleteFunc(out, func(value string) bool {
		return value == "" || len(value) > 128
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

func normalizeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out
}

func findBlocked(items []BlockedModel, model string) (BlockedModel, bool) {
	for _, item := range items {
		if strings.EqualFold(item.Model, model) {
			return item, true
		}
	}
	return BlockedModel{}, false
}

func cleanGroupName(name string) string {
	runes := []rune(strings.TrimSpace(name))
	if len(runes) > 40 {
		runes = runes[:40]
	}
	return string(runes)
}

func cleanGroupNote(note string) string {
	runes := []rune(strings.TrimSpace(note))
	if len(runes) > 200 {
		runes = runes[:200]
	}
	return string(runes)
}

func newGroupID() string {
	raw := make([]byte, 5)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("g%x", time.Now().UnixNano())
	}
	return "g" + hex.EncodeToString(raw)
}

func cloneGroup(group Group) Group {
	group.BlockedModels = slices.Clone(group.BlockedModels)
	return group
}
