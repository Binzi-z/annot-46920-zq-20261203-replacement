// Package rules defines the wire-level rule model, the finite alphabet, and
// the compiler that expands rules into fixed-length matching forms.
//
// A rule is an ordered list of atomic parts. Every part consumes exactly one
// character of an input string:
//   - a literal part is a single character of the alphabet;
//   - a range part "[lo-hi]" accepts one character whose alphabet index is in
//     the closed interval [lo, hi];
//   - an optional group is a contiguous, finite-length segment of parts that
//     may independently be present or absent.
//
// Parts listed in DropParts are fixed separators: they still have to match at
// their fixed position, but the character they consume is removed during
// normalization. Only literal parts may be declared as separators.
package rules

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// MaxPatternLength is the maximum serialized pattern length (parts joined
// without separators), as required by the specification.
const MaxPatternLength = 64

// MaxOptionalGroups bounds the number of independent optional segments; a rule
// therefore expands to at most 2^MaxOptionalGroups forms.
const MaxOptionalGroups = 12

// Rule is the wire representation of one rule, mirroring task/sample.json.
type Rule struct {
	ID       string   `json:"id"`
	Priority int      `json:"priority"`
	Parts    []string `json:"parts"`
	Owner    string   `json:"owner"`
	// DropParts lists 0-based part indices whose matched character is removed
	// during normalization.
	DropParts []int `json:"dropParts"`
	// OptionalGroups lists contiguous half-open part index ranges [start,end)
	// that may independently be omitted. Ranges must be in bounds, sorted and
	// non-overlapping. A part string may alternatively carry a trailing '?'
	// sugar, which expands to a one-part group (only when '?' is not in the
	// alphabet).
	OptionalGroups [][2]int `json:"optionalGroups,omitempty"`
}

// Alphabet is the finite, ordered character set of a service. The declaration
// order also defines the lexicographic ordering used for witness selection.
type Alphabet struct {
	chars []byte
	index map[byte]int
}

// NewAlphabet validates and builds an Alphabet. Characters must be single
// ASCII bytes, unique and non-empty.
func NewAlphabet(s string) (*Alphabet, error) {
	if s == "" {
		return nil, errors.New("alphabet must not be empty")
	}
	a := &Alphabet{index: make(map[byte]int, len(s))}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			return nil, fmt.Errorf("alphabet only supports ASCII characters, got multibyte rune in %q", s)
		}
		if _, dup := a.index[c]; dup {
			return nil, fmt.Errorf("alphabet %q contains duplicate character %q", s, string(c))
		}
		a.index[c] = i
		a.chars = append(a.chars, c)
	}
	return a, nil
}

// String returns the declared alphabet in declaration order.
func (a *Alphabet) String() string { return string(a.chars) }

// Size returns the number of characters.
func (a *Alphabet) Size() int { return len(a.chars) }

// IndexOf returns the alphabet index of a byte.
func (a *Alphabet) IndexOf(c byte) (int, bool) {
	idx, ok := a.index[c]
	return idx, ok
}

// Char returns the character at an alphabet index.
func (a *Alphabet) Char(idx int) byte { return a.chars[idx] }

// Less reports whether witness x sorts before y: first by length, then by
// alphabet declaration order at the first differing position.
func (a *Alphabet) Less(x, y string) bool {
	if len(x) != len(y) {
		return len(x) < len(y)
	}
	for i := 0; i < len(x); i++ {
		ix, _ := a.IndexOf(x[i])
		iy, _ := a.IndexOf(y[i])
		if ix != iy {
			return ix < iy
		}
	}
	return false
}

// part is a compiled atomic part: the closed interval [Lo,Hi] of alphabet
// indices accepted at this position (Lo == Hi for a literal).
type part struct {
	Lo, Hi int
	Drop   bool
}

// FormPart is one position of an expanded fixed-length form.
type FormPart struct {
	// PartIndex is the index of the originating part in the rule.
	PartIndex int
	Lo, Hi    int
	Drop      bool
}

// CompiledRule is an immutable, validated rule.
type CompiledRule struct {
	ID       string
	Owner    string
	Priority int
	// PatternText is parts joined without separators; its length is <= 64.
	PatternText string
	parts       []part
	groups      [][2]int
	// Forms are all fixed-length expansions (present/absent optional groups),
	// sorted by length then lexicographically by accepted alphabet interval.
	Forms [][]FormPart
	// formsByLength indexes Forms by their length.
	formsByLength map[int][][]FormPart
}

// Lengths returns every distinct input length this rule can accept.
func (r *CompiledRule) Lengths() []int {
	out := make([]int, 0, len(r.formsByLength))
	for n := range r.formsByLength {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// FormsOfLength returns the expanded forms accepting inputs of length n.
func (r *CompiledRule) FormsOfLength(n int) [][]FormPart { return r.formsByLength[n] }

// Compile validates a wire rule against the alphabet and expands its forms.
func Compile(a *Alphabet, r Rule) (*CompiledRule, error) {
	if strings.TrimSpace(r.ID) == "" {
		return nil, errors.New("rule id must not be empty")
	}
	if strings.TrimSpace(r.Owner) == "" {
		return nil, fmt.Errorf("rule %q: owner must not be empty", r.ID)
	}
	if r.Priority < 0 {
		return nil, fmt.Errorf("rule %q: priority must be >= 0", r.ID)
	}
	if len(r.Parts) == 0 {
		return nil, fmt.Errorf("rule %q: parts must not be empty", r.ID)
	}

	cr := &CompiledRule{ID: r.ID, Owner: r.Owner, Priority: r.Priority}
	drop := make(map[int]bool)
	for _, idx := range r.DropParts {
		if idx < 0 || idx >= len(r.Parts) {
			return nil, fmt.Errorf("rule %q: dropParts index %d out of range (have %d parts)", r.ID, idx, len(r.Parts))
		}
		drop[idx] = true
	}

	groups := append([][2]int(nil), r.OptionalGroups...)
	if _, hasQuestion := a.IndexOf('?'); !hasQuestion {
		for i, p := range r.Parts {
			if strings.HasSuffix(p, "?") {
				groups = append(groups, [2]int{i, i + 1})
			}
		}
	} else {
		for _, p := range r.Parts {
			if strings.HasSuffix(p, "?") {
				return nil, fmt.Errorf("rule %q: '?' is part of the alphabet and cannot mark an optional part", r.ID)
			}
		}
	}

	cr.parts = make([]part, len(r.Parts))
	var pattern strings.Builder
	for i, token := range r.Parts {
		token = strings.TrimSuffix(token, "?")
		if token == "" {
			return nil, fmt.Errorf("rule %q: part %d is empty", r.ID, i)
		}
		pattern.WriteString(token)
		lo, hi, err := parsePart(a, token)
		if err != nil {
			return nil, fmt.Errorf("rule %q part %d: %w", r.ID, i, err)
		}
		if drop[i] && lo != hi {
			return nil, fmt.Errorf("rule %q part %d: only a fixed literal separator can be dropped, range parts cannot", r.ID, i)
		}
		cr.parts[i] = part{Lo: lo, Hi: hi, Drop: drop[i]}
	}
	cr.PatternText = pattern.String()
	if len(cr.PatternText) > MaxPatternLength {
		return nil, fmt.Errorf("rule %q: pattern %q is %d chars, maximum is %d", r.ID, cr.PatternText, len(cr.PatternText), MaxPatternLength)
	}

	if err := validateGroups(r.ID, len(r.Parts), groups); err != nil {
		return nil, err
	}
	cr.groups = groups
	if len(groups) > MaxOptionalGroups {
		return nil, fmt.Errorf("rule %q: %d optional groups exceed maximum %d", r.ID, len(groups), MaxOptionalGroups)
	}

	if err := cr.expand(); err != nil {
		return nil, fmt.Errorf("rule %q: %w", r.ID, err)
	}
	return cr, nil
}

func parsePart(a *Alphabet, token string) (lo, hi int, err error) {
	if len(token) == 5 && token[0] == '[' && token[2] == '-' && token[4] == ']' {
		loIdx, ok1 := a.IndexOf(token[1])
		hiIdx, ok2 := a.IndexOf(token[3])
		if !ok1 || !ok2 {
			return 0, 0, fmt.Errorf("range %q uses characters outside alphabet %q", token, a.String())
		}
		if loIdx > hiIdx {
			return 0, 0, fmt.Errorf("range %q has lower bound after upper bound", token)
		}
		return loIdx, hiIdx, nil
	}
	if len(token) != 1 {
		return 0, 0, fmt.Errorf("part %q must be a single alphabet character or a [lo-hi] range", token)
	}
	idx, ok := a.IndexOf(token[0])
	if !ok {
		return 0, 0, fmt.Errorf("literal %q is outside alphabet %q", token, a.String())
	}
	return idx, idx, nil
}

func validateGroups(ruleID string, n int, groups [][2]int) error {
	sorted := append([][2]int(nil), groups...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i][0] < sorted[j][0] })
	for i, g := range sorted {
		if g[0] < 0 || g[1] > n || g[0] >= g[1] {
			return fmt.Errorf("rule %q: optional group [%d,%d) is invalid for %d parts", ruleID, g[0], g[1], n)
		}
		if i > 0 && g[0] < sorted[i-1][1] {
			return fmt.Errorf("rule %q: optional groups %v and %v overlap", ruleID, sorted[i-1], g)
		}
	}
	return nil
}

func (r *CompiledRule) expand() error {
	// Present-mask per group: iterate all 2^k choices deterministically.
	k := len(r.groups)
	total := 1 << k
	r.Forms = make([][]FormPart, 0, total)
	r.formsByLength = make(map[int][][]FormPart)
	for mask := 0; mask < total; mask++ {
		omitted := make(map[int]bool)
		for g := 0; g < k; g++ {
			if mask&(1<<g) == 0 {
				for p := r.groups[g][0]; p < r.groups[g][1]; p++ {
					omitted[p] = true
				}
			}
		}
		form := make([]FormPart, 0, len(r.parts))
		for idx, p := range r.parts {
			if omitted[idx] {
				continue
			}
			form = append(form, FormPart{PartIndex: idx, Lo: p.Lo, Hi: p.Hi, Drop: p.Drop})
		}
		r.Forms = append(r.Forms, form)
		r.formsByLength[len(form)] = append(r.formsByLength[len(form)], form)
	}
	// Deterministic ordering: length first, then lexicographic on the interval
	// sequence (lower bound dominates). Equal sequences keep expansion order.
	sort.SliceStable(r.Forms, func(i, j int) bool { return formLess(r.Forms[i], r.Forms[j]) })
	for n := range r.formsByLength {
		fs := r.formsByLength[n]
		sort.SliceStable(fs, func(i, j int) bool { return formLess(fs[i], fs[j]) })
		r.formsByLength[n] = fs
	}
	return nil
}

func formLess(a, b []FormPart) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := range a {
		if a[i].Lo != b[i].Lo {
			return a[i].Lo < b[i].Lo
		}
		if a[i].Hi != b[i].Hi {
			return a[i].Hi < b[i].Hi
		}
	}
	return false
}

// Matches reports whether the form accepts input; every byte must be in the
// alphabet and inside the position's interval.
func (a *Alphabet) Matches(form []FormPart, input string) bool {
	if len(form) != len(input) {
		return false
	}
	for i := 0; i < len(input); i++ {
		idx, ok := a.IndexOf(input[i])
		if !ok || idx < form[i].Lo || idx > form[i].Hi {
			return false
		}
	}
	return true
}

// Normalize removes the characters consumed by separator (drop) parts of the
// form. input must already match the form.
func Normalize(form []FormPart, input string) string {
	var b strings.Builder
	for i := 0; i < len(input); i++ {
		if !form[i].Drop {
			b.WriteByte(input[i])
		}
	}
	return b.String()
}
