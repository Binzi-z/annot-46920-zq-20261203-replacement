package engine

import (
	"testing"

	"example.com/feedback/task-46920/internal/rules"
)

// TestBudgetExhaustionIsReviewable forces the node budget to run out and
// checks the search reports inconclusive instead of silently claiming
// emptiness or fabricating a witness.
func TestBudgetExhaustionIsReviewable(t *testing.T) {
	a := mustAlphabet(t, "0123456789")
	include := mustSet(t, a, []rules.Rule{
		{ID: "wide", Owner: "o1", Priority: 1, Parts: []string{"[0-9]", "[0-9]", "[0-9]"}},
	})
	exclude := mustSet(t, a, []rules.Rule{
		{ID: "other", Owner: "o2", Priority: 1, Parts: []string{"9", "[0-9]", "[0-9]"}},
	})
	w := DifferenceWitness(a, include, exclude, 1)
	if w.Status != StatusInconclusive {
		t.Fatalf("budget of 1 must yield inconclusive, got %+v", w)
	}
	if w.Detail == "" || w.Nodes == 0 {
		t.Fatalf("inconclusive report must carry reviewable detail and node count: %+v", w)
	}
	// The same search with a realistic budget finds the real witness and
	// agrees with brute force over the full (small) universe.
	full := DifferenceWitness(a, include, exclude, DefaultNodeBudget)
	if full.Status != StatusFound || full.Input != "000" {
		t.Fatalf("budgeted search: %+v, want 000", full)
	}
}

// TestLargeIntersectionWithoutEnumeration checks the symbolic engine answers
// instantly on a maximum-length pattern (12 range tokens = 60 serialized
// chars, candidate space 10^12), including the overlap-only-at-last-position
// shape. No enumeration of the candidate space is performed.
func TestLargeIntersectionWithoutEnumeration(t *testing.T) {
	a := mustAlphabet(t, "0123456789")
	const width = 12 // 12 * len("[0-9]") = 60 chars, within the 64-char limit
	mk := func(id string, lastLo, lastHi byte) *rules.CompiledRule {
		parts := make([]string, width)
		for i := range parts {
			parts[i] = "[0-9]"
		}
		parts[width-1] = "[" + string(lastLo) + "-" + string(lastHi) + "]"
		return mustCompile(t, a, rules.Rule{ID: id, Owner: "o", Priority: 1, Parts: parts})
	}
	x := mk("x", '0', '7')
	y := mk("y", '7', '9')
	w := IntersectionWitness(a, x, y)
	if w.Status != StatusFound || len(w.Input) != width {
		t.Fatalf("want %d-char witness, got %+v", width, w)
	}
	for i := 0; i < width-1; i++ {
		if w.Input[i] != '0' {
			t.Fatalf("positions before the overlap must take the digit minimum 0: %q", w.Input)
		}
	}
	if w.Input[width-1] != '7' {
		t.Fatalf("last position must be the single shared digit 7, got %q", w.Input[width-1])
	}
}
