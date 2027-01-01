package autocompact

import (
	"fmt"
	"strconv"
	"strings"
)

// Target is the one matching rule retained while resolving a launch window.
type Target struct {
	Tokens     int32
	Percent    int64
	UseDefault bool
}

func (t Target) Limit(window int64) int64 {
	if t.UseDefault && window > 0 {
		return min(Default, max(1, window*7/10))
	}
	if t.Percent > 0 {
		return (window*t.Percent + 99) / 100
	}
	return int64(t.Tokens)
}

type Rules map[string]Target

func Parse(text string, validAgent, validModel func(string) bool) (Rules, error) {
	if text == "" {
		return nil, nil
	}
	if len(text) > 4096 || strings.Count(text, ",") >= 64 {
		return nil, fmt.Errorf("use up to 64 rules and 4096 bytes")
	}
	rules := Rules{}
	for i, part := range strings.Split(text, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		key = strings.TrimSpace(key)
		agent, model, _ := strings.Cut(key, "/")
		if agent != "*" && !validAgent(agent) || model != "*" && !validModel(model) {
			return nil, fmt.Errorf("rule %d: expected agent/model, e.g. claude/*", i+1)
		}
		if _, exists := rules[key]; exists {
			return nil, fmt.Errorf("rule %d: duplicate agent/model", i+1)
		}
		digits, percent := strings.CutSuffix(strings.TrimSpace(value), "%")
		n, err := strconv.ParseUint(digits, 10, 32)
		if err != nil || n > 1_000_000 || percent && (n == 0 || n > 100) {
			return nil, fmt.Errorf("rule %d: expected 0 to 1000000 tokens or 1%% to 100%%", i+1)
		}
		if percent {
			rules[key] = Target{Percent: int64(n)}
		} else {
			rules[key] = Target{Tokens: int32(n)}
		}
	}
	return rules, nil
}

func (rules Rules) Match(agent, model string) (Target, bool) {
	for _, key := range []string{agent + "/" + model, agent + "/*", "*/" + model, "*/*"} {
		if t, ok := rules[key]; ok {
			return t, true
		}
	}
	return Target{}, false
}
