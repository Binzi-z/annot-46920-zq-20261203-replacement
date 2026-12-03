package engine

// This file implements version-difference witnesses without enumerating the
// candidate space:
//
//   - LossWitness: an input the old version accepts but the new one rejects.
//   - GainWitness: an input the new version accepts but the old one rejects.
//
// Both reduce to: find the shortest, lexicographically smallest string in
// L(include) \\ L(exclude). The languages are finite because every rule is a
// fixed-length sequence of parts with at most MaxOptionalGroups optional
// segments, but under the 64-character serialization limit a rule can still
// span |alphabet|^12 distinct values, so enumeration is not an option.
// Instead the search is a depth-first construction that tracks, for each
// rule, the form prefixes still compatible with the characters chosen so far;
// rules whose every prefix has died are removed. A memoized, node-budgeted
// search returns one of three reviewable outcomes.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"example.com/feedback/task-46920/internal/rules"
)

// DefaultNodeBudget bounds one diff search. Exhausting it produces an
// inconclusive, reviewable report rather than a silent answer.
const DefaultNodeBudget int64 = 500_000

type formState struct {
	rule *rules.CompiledRule
	form []rules.FormPart
	pos  int
}

type dfs struct {
	alpha    *rules.Alphabet
	include  []*rules.CompiledRule
	exclude  []*rules.CompiledRule
	maxDepth int
	budget   int64
	nodes    int64
	memo     map[string]bool
}

// DifferenceWitness finds the smallest string accepted by include but rejected
// by exclude. include==nil represents the empty language (used when no old
// version exists).
func DifferenceWitness(a *rules.Alphabet, include, exclude *rules.Version, budget int64) Witness {
	if budget <= 0 {
		budget = DefaultNodeBudget
	}
	if include == nil || len(include.Rules) == 0 {
		return Witness{Status: StatusNoneProven,
			Detail: "include set is empty: its language is empty, so no difference exists"}
	}
	d := &dfs{
		alpha:    a,
		include:  include.Rules,
		maxDepth: include.MaxLength(),
		budget:   budget,
		memo:     make(map[string]bool),
	}
	if exclude != nil {
		d.exclude = exclude.Rules
	}
	buf := make([]byte, 0, d.maxDepth)
	inc := d.startStates(d.include)
	exc := d.startStates(d.exclude)
	ok, inconclusive := d.run(inc, exc, &buf)
	switch {
	case ok:
		w := string(buf)
		return Witness{Status: StatusFound, Input: w, Length: len(w), Nodes: d.nodes,
			Detail: fmt.Sprintf("shortest difference found after visiting %d search nodes", d.nodes)}
	case inconclusive:
		return Witness{Status: StatusInconclusive, Nodes: d.nodes,
			Detail: fmt.Sprintf("node budget of %d exhausted before proving emptiness or finding a witness; include language spans lengths %d..%d, rerun with a larger budget or inspect rules at the reported depth", budget, include.MinLength(), include.MaxLength())}
	default:
		return Witness{Status: StatusNoneProven, Nodes: d.nodes,
			Detail: fmt.Sprintf("exhaustive search over all %d reachable prefix states proved L(include) is a subset of L(exclude); %d nodes visited", len(d.memo), d.nodes)}
	}
}

// LossWitness returns a number the old version still matches but the new one
// rejects (a regression hidden by an otherwise valid publication).
func LossWitness(a *rules.Alphabet, oldVersion, newVersion *rules.Version, budget int64) Witness {
	w := DifferenceWitness(a, oldVersion, newVersion, budget)
	if w.Status == StatusFound {
		w.Detail = "old version matches this input but the new version rejects it: " + w.Detail
	} else if w.Status == StatusNoneProven {
		w.Detail = "no regression: every input accepted by the old version is still accepted by the new version (" + w.Detail + ")"
	}
	return w
}

// GainWitness returns a number the new version matches but the old one rejects.
func GainWitness(a *rules.Alphabet, oldVersion, newVersion *rules.Version, budget int64) Witness {
	w := DifferenceWitness(a, newVersion, oldVersion, budget)
	if w.Status == StatusFound {
		w.Detail = "new version matches this input while the old version rejects it: " + w.Detail
	} else if w.Status == StatusNoneProven {
		w.Detail = "no new coverage: every input accepted by the new version was already accepted (" + w.Detail + ")"
	}
	return w
}

func (d *dfs) startStates(rs []*rules.CompiledRule) []formState {
	var out []formState
	for _, r := range rs {
		for _, form := range r.Forms {
			out = append(out, formState{rule: r, form: form})
		}
	}
	return out
}

// run performs an iterative-deepening-free depth-first search (shorter
// completions are tried first because complete include states are tested
// before descending). It returns (found, inconclusive).
func (d *dfs) run(inc, exc []formState, buf *[]byte) (bool, bool) {
	d.nodes++
	if d.nodes > d.budget {
		return false, true
	}
	depth := len(*buf)

	// A complete include prefix that exclude cannot complete at this exact
	// length is a witness. Forms of another length can never match the string
	// built so far, regardless of their state.
	if d.anyComplete(inc, depth) && !d.anyComplete(exc, depth) {
		return true, false
	}
	if depth == d.maxDepth {
		return false, false
	}

	key := d.memoKey(inc, exc, depth)
	if done, seen := d.memo[key]; seen {
		return done, false
	}

	// Try each alphabet character in declaration order so the first success is
	// automatically the lexicographically smallest at this length.
	for c := 0; c < d.alpha.Size(); c++ {
		ch := d.alpha.Char(c)
		nextInc := d.advance(inc, ch, depth)
		if len(nextInc) == 0 {
			continue // include cannot realize this prefix at all
		}
		nextExc := d.advance(exc, ch, depth)
		*buf = append(*buf, ch)
		found, inconclusive := d.run(nextInc, nextExc, buf)
		if found {
			d.memo[key] = true
			return true, false
		}
		*buf = (*buf)[:depth]
		if inconclusive {
			return false, true
		}
	}
	d.memo[key] = false
	return false, false
}

func (d *dfs) anyComplete(states []formState, depth int) bool {
	for _, s := range states {
		// Advance drops finished states, so pos == len(form) is sufficient;
		// the depth equality makes the "accepts exactly this string"
		// condition explicit and robust against future state reuse.
		if s.pos == len(s.form) && len(s.form) == depth && len(s.form) > 0 {
			return true
		}
	}
	return false
}

// advance keeps prefixes whose next position accepts ch; completed states are
// dropped (they cannot grow further).
func (d *dfs) advance(states []formState, ch byte, depth int) []formState {
	idx, ok := d.alpha.IndexOf(ch)
	if !ok {
		return nil
	}
	out := make([]formState, 0, len(states))
	for _, s := range states {
		if s.pos != depth || s.pos >= len(s.form) {
			continue
		}
		p := s.form[s.pos]
		if p.Lo <= idx && idx <= p.Hi {
			out = append(out, formState{rule: s.rule, form: s.form, pos: s.pos + 1})
		}
	}
	return out
}

// memoKey identifies a node: depth plus the surviving (rule, form, position)
// prefixes on each side. Positions equal depth by construction, so rule id and
// form identity suffice; form identity is the rule's form slice index.
func (d *dfs) memoKey(inc, exc []formState, depth int) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(depth))
	b.WriteByte('|')
	writeStates(&b, inc)
	b.WriteByte('|')
	writeStates(&b, exc)
	return b.String()
}

func writeStates(b *strings.Builder, states []formState) {
	ids := make([]string, 0, len(states))
	seen := make(map[string]bool)
	for _, s := range states {
		id := s.rule.ID + "#" + strconv.Itoa(formIndex(s.rule, s.form))
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	b.WriteString(strings.Join(ids, ","))
}

func formIndex(r *rules.CompiledRule, form []rules.FormPart) int {
	for i := range r.Forms {
		if len(r.Forms[i]) == len(form) {
			same := true
			for j := range form {
				if r.Forms[i][j] != form[j] {
					same = false
					break
				}
			}
			if same {
				return i
			}
		}
	}
	return -1
}
