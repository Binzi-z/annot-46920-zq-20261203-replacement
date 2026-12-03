package rules

import (
	"fmt"
	"sort"
)

// Version is an immutable, published rule set. A failed publish never reaches
// this type and therefore never mutates any existing version.
type Version struct {
	ID       int64
	Note     string
	Alphabet *Alphabet
	// Wire retains the original rule definitions for inspection endpoints.
	Wire      []Rule
	Rules     []*CompiledRule
	byID      map[string]*CompiledRule
	byLength  map[int][]*CompiledRule
	minLength int
	maxLength int
}

// BuildSet compiles and cross-validates a candidate rule set. The returned
// set is internally consistent (unique ids) but is NOT conflict-checked:
// conflict analysis lives in the engine package and is required before a set
// can be published.
func BuildSet(a *Alphabet, rs []Rule) (*Version, error) {
	if len(rs) == 0 {
		return nil, fmt.Errorf("rule set must contain at least one rule")
	}
	v := &Version{
		Alphabet:  a,
		Wire:      append([]Rule(nil), rs...),
		Rules:     make([]*CompiledRule, 0, len(rs)),
		byID:      make(map[string]*CompiledRule),
		byLength:  make(map[int][]*CompiledRule),
		minLength: 1 << 30,
	}
	// Deterministic processing order: input order is preserved on the version,
	// but compilation errors must be reproducible regardless of slice order.
	for i := range rs {
		cr, err := Compile(a, rs[i])
		if err != nil {
			return nil, err
		}
		if _, dup := v.byID[cr.ID]; dup {
			return nil, fmt.Errorf("duplicate rule id %q", cr.ID)
		}
		v.byID[cr.ID] = cr
		v.Rules = append(v.Rules, cr)
		for _, n := range cr.Lengths() {
			v.byLength[n] = append(v.byLength[n], cr)
			if n < v.minLength {
				v.minLength = n
			}
			if n > v.maxLength {
				v.maxLength = n
			}
		}
	}
	return v, nil
}

// Rule looks up a compiled rule by id.
func (v *Version) Rule(id string) (*CompiledRule, bool) {
	cr, ok := v.byID[id]
	return cr, ok
}

// MinLength is the shortest input any rule in the set accepts.
func (v *Version) MinLength() int { return v.minLength }

// MaxLength is the longest input any rule in the set accepts.
func (v *Version) MaxLength() int { return v.maxLength }

// Match is one rule accepting an input.
type Match struct {
	RuleID     string `json:"ruleId"`
	Owner      string `json:"owner"`
	Priority   int    `json:"priority"`
	Normalized string `json:"normalized"`
}

// Classification is the result of explaining one number against one version.
type Classification struct {
	VersionID  int64   `json:"versionId"`
	Input      string  `json:"input"`
	Matched    bool    `json:"matched"`
	Owner      string  `json:"owner,omitempty"`
	RuleID     string  `json:"ruleId,omitempty"`
	Normalized string  `json:"normalized,omitempty"`
	AllMatches []Match `json:"allMatches,omitempty"`
}

// Classify explains input deterministically. Every byte must belong to the
// alphabet. Among accepting rules the smallest priority wins; same-priority
// acceptors are only reachable in published sets when they agree on owner and
// normalization, so the smallest rule id is a stable tie-breaker.
func (v *Version) Classify(input string) (Classification, error) {
	for i := 0; i < len(input); i++ {
		if _, ok := v.Alphabet.IndexOf(input[i]); !ok {
			return Classification{}, fmt.Errorf("input %q contains character %q outside alphabet %q", input, string(input[i]), v.Alphabet.String())
		}
	}
	res := Classification{VersionID: v.ID, Input: input}
	candidates := v.byLength[len(input)]
	var matches []Match
	for _, cr := range candidates {
		if m, ok := matchRule(v.Alphabet, cr, input); ok {
			matches = append(matches, m)
		}
	}
	if len(matches) == 0 {
		return res, nil
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Priority != matches[j].Priority {
			return matches[i].Priority < matches[j].Priority
		}
		return matches[i].RuleID < matches[j].RuleID
	})
	res.Matched = true
	res.AllMatches = matches
	winner := matches[0]
	res.RuleID = winner.RuleID
	res.Owner = winner.Owner
	res.Normalized = winner.Normalized
	return res, nil
}

func matchRule(a *Alphabet, cr *CompiledRule, input string) (Match, bool) {
	for _, form := range cr.FormsOfLength(len(input)) {
		if a.Matches(form, input) {
			return Match{
				RuleID:     cr.ID,
				Owner:      cr.Owner,
				Priority:   cr.Priority,
				Normalized: Normalize(form, input),
			}, true
		}
	}
	return Match{}, false
}
