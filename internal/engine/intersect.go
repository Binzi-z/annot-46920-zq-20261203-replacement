// Package engine implements the symbolic algorithms that never enumerate the
// candidate number space:
//
//   - pairwise intersection witnesses for same-priority conflict detection;
//   - bounded depth-first search for version-difference witnesses (a number
//     the old version still matches but the new one drops, and vice versa).
//
// Every part consumes exactly one position, so two forms can only intersect
// when they have equal length; at each position the intersection of the two
// alphabet intervals is again an interval. Finding the lexicographically
// smallest accepted string is therefore a per-position greedy choice with
// memoized feasibility checks. At the 64-character serialization limit a rule
// can still span 10^12 distinct values (12 [0-9] range tokens), so candidate
// enumeration is never a viable implementation.
package engine

import (
	"fmt"

	"example.com/feedback/task-46920/internal/rules"
)

// WitnessStatus mirrors the three reviewable outcomes of a search.
type WitnessStatus string

const (
	// StatusFound means a concrete witness input was produced.
	StatusFound WitnessStatus = "found"
	// StatusNoneProven means the search exhaustively proved no witness exists.
	StatusNoneProven WitnessStatus = "none_proven"
	// StatusInconclusive means the node budget was exhausted before either
	// proving emptiness or constructing a witness; the report carries enough
	// detail to reproduce the search manually.
	StatusInconclusive WitnessStatus = "inconclusive"
)

// Witness is a reviewable search outcome.
type Witness struct {
	Status WitnessStatus `json:"status"`
	Input  string        `json:"input,omitempty"`
	Length int           `json:"length,omitempty"`
	// Detail is always populated and explains how the conclusion was reached.
	Detail string `json:"detail"`
	Nodes  int64  `json:"nodesVisited"`
}

// Conflict describes one rejected same-priority rule pair.
type Conflict struct {
	RuleA   string  `json:"ruleA"`
	RuleB   string  `json:"ruleB"`
	Reason  string  `json:"reason"`
	Witness Witness `json:"witness"`
}

type interval struct{ lo, hi int }

// formIntervals converts a form into per-position alphabet intervals.
func formIntervals(f []rules.FormPart) []interval {
	out := make([]interval, len(f))
	for i, p := range f {
		out[i] = interval{p.Lo, p.Hi}
	}
	return out
}

// intersect returns the intersection of two equal-length form interval rows.
func intersect(x, y []interval) ([]interval, bool) {
	if len(x) != len(y) {
		return nil, false
	}
	out := make([]interval, len(x))
	for i := range x {
		lo := x[i].lo
		if y[i].lo > lo {
			lo = y[i].lo
		}
		hi := x[i].hi
		if y[i].hi < hi {
			hi = y[i].hi
		}
		if lo > hi {
			return nil, false
		}
		out[i] = interval{lo, hi}
	}
	return out, true
}

// smallestWitness returns the shortest (and at that length, lexicographically
// smallest according to the alphabet) string accepted by any pair of forms.
// It is exact: no search budget is needed because feasibility of an interval
// row is local to each position.
func smallestWitness(a *rules.Alphabet, fa, fb []rules.FormPart) (string, bool) {
	ix, iy := formIntervals(fa), formIntervals(fb)
	row, ok := intersect(ix, iy)
	if !ok {
		return "", false
	}
	buf := make([]byte, len(row))
	for i, seg := range row {
		buf[i] = a.Char(seg.lo)
	}
	return string(buf), true
}

// IntersectionWitness finds the lexicographically smallest string in the
// intersection of the languages of two rules, or proves the intersection is
// empty. Forms are processed by increasing length, and ties use the
// alphabet-ordered per-position minimum, which yields the globally smallest
// witness under the (length, lexicographic) ordering.
func IntersectionWitness(a *rules.Alphabet, x, y *rules.CompiledRule) Witness {
	var nodes int64
	best := ""
	found := false
	for _, n := range x.Lengths() {
		ys := y.FormsOfLength(n)
		if len(ys) == 0 {
			continue
		}
		for _, fx := range x.FormsOfLength(n) {
			for _, fy := range ys {
				nodes++
				w, ok := smallestWitness(a, fx, fy)
				if !ok {
					continue
				}
				if !found || a.Less(w, best) {
					best, found = w, true
				}
			}
		}
	}
	if found {
		return Witness{Status: StatusFound, Input: best, Length: len(best),
			Detail: fmt.Sprintf("intersection of rules %q and %q is non-empty; %d form pairs checked", x.ID, y.ID, nodes),
			Nodes:  nodes}
	}
	return Witness{Status: StatusNoneProven,
		Detail: fmt.Sprintf("all %d same-length form pairs of rules %q and %q have disjoint position intervals; intersection is empty", nodes, x.ID, y.ID),
		Nodes:  nodes}
}

// equivalentOnIntersection reports whether two rules necessarily produce the
// same owner and normalization for every input in their intersection. Owners
// are compared directly. Normalization is deterministic per form, so two
// forms normalize identically on shared inputs exactly when their drop masks
// agree position by position.
func equivalentOnIntersection(fa, fb []rules.FormPart) bool {
	if len(fa) != len(fb) {
		return false
	}
	for i := range fa {
		if fa[i].Drop != fb[i].Drop {
			return false
		}
	}
	return true
}

// CheckConflicts validates a candidate set for publication. Only rules at the
// same priority can conflict: different priorities are an intentional
// override (the higher priority rule wins). A pair conflicts when it accepts
// a shared input and either the owners differ or the normalization of that
// shared input differs. Conflicts are returned sorted by the (length,
// lexicographic) order of their witness, so the first entry is the globally
// smallest real conflict input.
func CheckConflicts(a *rules.Alphabet, v *rules.Version) []Conflict {
	var conflicts []Conflict
	for i := 0; i < len(v.Rules); i++ {
		for j := i + 1; j < len(v.Rules); j++ {
			x, y := v.Rules[i], v.Rules[j]
			if x.Priority != y.Priority {
				continue
			}
			if c := pairConflict(a, x, y); c != nil {
				conflicts = append(conflicts, *c)
			}
		}
	}
	sortConflicts(a, conflicts)
	return conflicts
}

func pairConflict(a *rules.Alphabet, x, y *rules.CompiledRule) *Conflict {
	ownerDiffers := x.Owner != y.Owner
	var best string
	found := false
	var nodes int64
	for _, n := range x.Lengths() {
		ys := y.FormsOfLength(n)
		if len(ys) == 0 {
			continue
		}
		for _, fx := range x.FormsOfLength(n) {
			for _, fy := range ys {
				nodes++
				w, ok := smallestWitness(a, fx, fy)
				if !ok {
					continue
				}
				if !ownerDiffers && equivalentOnIntersection(fx, fy) {
					// Same owner and identical drop mask on the shared input:
					// the two rules are redundant, not conflicting.
					continue
				}
				if !found || a.Less(w, best) {
					best, found = w, true
				}
			}
		}
	}
	if !found {
		return nil
	}
	reason := "same-priority rules accept the same input with different owners"
	if !ownerDiffers {
		reason = "same-priority rules share an owner but normalize the same input differently (declared separators differ)"
	}
	return &Conflict{
		RuleA:  x.ID,
		RuleB:  y.ID,
		Reason: reason,
		Witness: Witness{Status: StatusFound, Input: best, Length: len(best), Nodes: nodes,
			Detail: fmt.Sprintf("smallest input accepted by both rule %q and rule %q", x.ID, y.ID)},
	}
}

func sortConflicts(a *rules.Alphabet, cs []Conflict) {
	for i := 1; i < len(cs); i++ {
		for j := i; j > 0; j-- {
			if a.Less(cs[j].Witness.Input, cs[j-1].Witness.Input) {
				cs[j], cs[j-1] = cs[j-1], cs[j]
			} else {
				break
			}
		}
	}
}
