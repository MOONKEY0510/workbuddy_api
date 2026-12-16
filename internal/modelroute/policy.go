// Package modelroute resolves model names for all inbound protocols.
package modelroute

import (
	"fmt"
	"maps"
	"regexp"
	"strings"
	"unicode"
)

type Rule struct {
	Match           string   `json:"match"`
	Target          string   `json:"target,omitempty"`
	Targets         []string `json:"targets,omitempty"`
	OverrideCatalog bool     `json:"override_catalog,omitempty"`
}

type Visibility struct {
	Hidden  []string `json:"hidden"`
	Blocked []string `json:"blocked"`
}

type Config struct {
	Routes []Rule     `json:"model_routes"`
	Models Visibility `json:"models"`
}

// Policy is compiled before the config file or running snapshot changes.
type Policy struct {
	config  Config
	match   []*regexp.Regexp
	hidden  map[string]bool
	blocked []*regexp.Regexp
}

func (p *Policy) Config() Config {
	if p == nil {
		return Config{}
	}
	return p.config
}

func prefixed(id string) bool {
	return strings.HasPrefix(id, "cn:") || strings.HasPrefix(id, "global:")
}

func Canonical(id string) string {
	if prefixed(id) {
		return id
	}
	return "cn:" + id
}

func valid(id string) bool {
	return len(id) > 0 && len(id) <= 512 && !strings.ContainsAny(id, ",，") &&
		strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0 &&
		id != "cn:" && id != "global:"
}

func pattern(id string) *regexp.Regexp {
	parts := strings.Split(id, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return regexp.MustCompile("(?i)^" + strings.Join(parts, "(.*)") + "$")
}

func (r Rule) destinations() []string {
	if r.Target != "" {
		return []string{r.Target}
	}
	return r.Targets
}

func Compile(cfg Config) (*Policy, error) {
	p := &Policy{config: cfg, hidden: map[string]bool{}}
	for i, r := range cfg.Routes {
		if !valid(r.Match) {
			return nil, fmt.Errorf("model_routes[%d].match 无效", i)
		}
		targets := r.destinations()
		if (r.Target != "" && len(r.Targets) > 0) || len(targets) == 0 || len(targets) > 16 {
			return nil, fmt.Errorf("model_routes[%d] 请选择 target 或 targets，目标数量为 1 到 16 个", i)
		}
		for _, t := range targets {
			stars := strings.Count(t, "*")
			if !valid(t) || stars > 1 || (stars == 1 && strings.Count(r.Match, "*") != 1) {
				return nil, fmt.Errorf("model_routes[%d] 目标 %q 无效，替换时匹配和目标各需一个 *", i, t)
			}
		}
		p.match = append(p.match, pattern(r.Match))
	}
	for _, id := range cfg.Models.Hidden {
		if !valid(id) || strings.Contains(id, "*") {
			return nil, fmt.Errorf("models.hidden 需要精确模型名，收到 %q", id)
		}
		if prefixed(id) {
			p.hidden[id] = true
		} else {
			p.hidden["cn:"+id] = true
			p.hidden["global:"+id] = true
		}
	}
	for _, id := range cfg.Models.Blocked {
		if !valid(id) || !prefixed(id) {
			return nil, fmt.Errorf("models.blocked 中的 %q 需要 cn: 或 global: 前缀", id)
		}
		p.blocked = append(p.blocked, pattern(id))
	}
	return p, nil
}

func (p *Policy) Visible(id string) bool {
	if p == nil {
		return true
	}
	id = Canonical(id)
	if p.hidden[id] {
		return false
	}
	for _, re := range p.blocked {
		if re.MatchString(id) {
			return false
		}
	}
	return true
}

// Resolve is single-pass. Only a matching rule with catalog protection needs discovery.
func (p *Policy) Resolve(id string, known func(string) bool) []string {
	if p == nil {
		return []string{id}
	}
	if !p.Visible(id) {
		return nil
	}
	for i, r := range p.config.Routes {
		if prefixed(id) && !prefixed(r.Match) {
			continue
		}
		m := p.match[i].FindStringSubmatch(id)
		if m == nil {
			continue
		}
		if !r.OverrideCatalog && known(Canonical(id)) {
			break
		}
		var targets []string
		seen := map[string]bool{}
		for _, t := range r.destinations() {
			if len(m) == 2 {
				t = strings.Replace(t, "*", m[1], 1)
			}
			key := Canonical(t)
			if valid(t) && p.Visible(t) && !seen[key] {
				targets = append(targets, t)
				seen[key] = true
			}
		}
		return targets
	}
	return []string{id}
}

// Catalog keeps native metadata and advertises only aliases with a listed target.
func (p *Policy) Catalog(rows []map[string]any) []map[string]any {
	if p == nil {
		return rows
	}
	index := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		if id, ok := row["id"].(string); ok {
			index[Canonical(id)] = row
		}
	}
	known := func(id string) bool { return index[id] != nil }
	out := make([]map[string]any, 0, len(rows))
	seen := map[string]bool{}
	add := func(id string) {
		if seen[id] {
			return
		}
		destinations := p.Resolve(id, known)
		var ids []string
		for _, dest := range destinations {
			if key := Canonical(dest); known(key) {
				ids = append(ids, key)
			}
		}
		if len(ids) == 0 {
			return
		}
		seen[id] = true
		row := index[ids[0]]
		if ids[0] != id || len(ids) > 1 {
			row = maps.Clone(row)
			row["id"], row["routed_to"] = id, ids[0]
			if len(ids) > 1 {
				row["routed_targets"] = ids
			}
		}
		out = append(out, row)
	}
	for _, row := range rows {
		if id, ok := row["id"].(string); ok {
			add(id)
		}
	}
	for _, r := range p.config.Routes {
		if !strings.Contains(r.Match, "*") {
			add(r.Match)
		}
	}
	return out
}
