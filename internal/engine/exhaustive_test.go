package engine

import (
	"math/rand"
	"sort"
	"testing"

	"example.com/feedback/task-46920/internal/rules"
)

func mustAlphabet(t *testing.T, s string) *rules.Alphabet {
	t.Helper()
	a, err := rules.NewAlphabet(s)
	if err != nil {
		t.Fatalf("alphabet: %v", err)
	}
	return a
}

func mustCompile(t *testing.T, a *rules.Alphabet, r rules.Rule) *rules.CompiledRule {
	t.Helper()
	cr, err := rules.Compile(a, r)
	if err != nil {
		t.Fatalf("compile %q: %v", r.ID, err)
	}
	return cr
}

func mustSet(t *testing.T, a *rules.Alphabet, rs []rules.Rule) *rules.Version {
	t.Helper()
	v, err := rules.BuildSet(a, rs)
	if err != nil {
		t.Fatalf("BuildSet: %v", err)
	}
	return v
}

// enumerateAll returns every string over the alphabet with length in [1,max].
func enumerateAll(a *rules.Alphabet, max int) []string {
	var out []string
	var rec func(buf []byte)
	rec = func(buf []byte) {
		if len(buf) > 0 {
			out = append(out, string(buf))
		}
		if len(buf) == max {
			return
		}
		for i := 0; i < a.Size(); i++ {
			rec(append(buf, a.Char(i)))
		}
	}
	rec(nil)
	return out
}

// bruteMatches lists every enumerated string accepted by a rule, alongside
// the normalization produced by whichever form accepts it.
func bruteMatches(a *rules.Alphabet, cr *rules.CompiledRule, space []string) map[string]string {
	out := make(map[string]string)
	for _, s := range space {
		for _, form := range cr.FormsOfLength(len(s)) {
			if a.Matches(form, s) {
				out[s] = rules.Normalize(form, s)
				break
			}
		}
	}
	return out
}

func bruteSetMatches(a *rules.Alphabet, v *rules.Version, space []string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, cr := range v.Rules {
		for s := range bruteMatches(a, cr, space) {
			out[s] = struct{}{}
		}
	}
	return out
}

// smallestIn returns the minimum of keys under the (length, lex) order.
func smallestIn(a *rules.Alphabet, keys map[string]struct{}) (string, bool) {
	best := ""
	first := true
	for k := range keys {
		if first || a.Less(k, best) {
			best, first = k, false
		}
	}
	return best, !first
}

// TestIntersectionEmpty verifies the disjoint case and the engine's
// none_proven verdict against full enumeration.
func TestIntersectionEmpty(t *testing.T) {
	a := mustAlphabet(t, "0123")
	x := mustCompile(t, a, rules.Rule{ID: "x", Owner: "o1", Priority: 1, Parts: []string{"0", "[0-3]"}})
	y := mustCompile(t, a, rules.Rule{ID: "y", Owner: "o2", Priority: 1, Parts: []string{"1", "[0-3]"}})

	w := IntersectionWitness(a, x, y)
	if w.Status != StatusNoneProven {
		t.Fatalf("want none_proven, got %+v", w)
	}
	space := enumerateAll(a, 2)
	mx, my := bruteMatches(a, x, space), bruteMatches(a, y, space)
	for s := range mx {
		if _, ok := my[s]; ok {
			t.Fatalf("brute force found intersection %q that symbolic engine missed", s)
		}
	}
}

// TestOverlapOnlyAtLastPosition builds two interval rows disjoint at every
// position except the final one, where exactly one character is shared.
func TestOverlapOnlyAtLastPosition(t *testing.T) {
	a := mustAlphabet(t, "0123456789")
	x := mustCompile(t, a, rules.Rule{ID: "x", Owner: "o1", Priority: 1,
		Parts: []string{"4", "2", "[0-7]"}})
	y := mustCompile(t, a, rules.Rule{ID: "y", Owner: "o2", Priority: 1,
		Parts: []string{"4", "2", "[7-9]"}})

	w := IntersectionWitness(a, x, y)
	if w.Status != StatusFound || w.Input != "427" {
		t.Fatalf("want witness 427, got %+v", w)
	}
	space := enumerateAll(a, 3)
	mx, my := bruteMatches(a, x, space), bruteMatches(a, y, space)
	var shared []string
	for s := range mx {
		if _, ok := my[s]; ok {
			shared = append(shared, s)
		}
	}
	sort.Strings(shared)
	if len(shared) != 1 || shared[0] != "427" {
		t.Fatalf("brute force shared set = %v, want [427]", shared)
	}

	// Conflict publication must be rejected with the same witness.
	v := mustSet(t, a, []rules.Rule{
		{ID: "x", Owner: "o1", Priority: 1, Parts: []string{"4", "2", "[0-7]"}},
		{ID: "y", Owner: "o2", Priority: 1, Parts: []string{"4", "2", "[7-9]"}},
	})
	conflicts := CheckConflicts(a, v)
	if len(conflicts) != 1 || conflicts[0].Witness.Input != "427" {
		t.Fatalf("conflicts = %+v", conflicts)
	}
}

// TestSameOwnerDifferentNormalization covers the subtle case: equal owner,
// equal input, but the declared separators differ so normalization diverges.
func TestSameOwnerDifferentNormalization(t *testing.T) {
	a := mustAlphabet(t, "0123456789-")
	x := mustCompile(t, a, rules.Rule{ID: "dashed", Owner: "shop", Priority: 3,
		Parts: []string{"4", "-", "[0-9]"}, DropParts: []int{1}})
	y := mustCompile(t, a, rules.Rule{ID: "kept", Owner: "shop", Priority: 3,
		Parts: []string{"4", "-", "[0-9]"}})

	w := IntersectionWitness(a, x, y)
	if w.Status != StatusFound || w.Input != "4-0" {
		t.Fatalf("want intersection witness 4-0, got %+v", w)
	}
	v := mustSet(t, a, []rules.Rule{
		{ID: "dashed", Owner: "shop", Priority: 3, Parts: []string{"4", "-", "[0-9]"}, DropParts: []int{1}},
		{ID: "kept", Owner: "shop", Priority: 3, Parts: []string{"4", "-", "[0-9]"}},
	})
	conflicts := CheckConflicts(a, v)
	if len(conflicts) != 1 {
		t.Fatalf("want 1 normalization conflict, got %+v", conflicts)
	}
	if got := conflicts[0].Witness.Input; got != "4-0" {
		t.Fatalf("witness = %q, want 4-0", got)
	}
	// Demonstrate the divergence explicitly.
	mx := bruteMatches(a, x, enumerateAll(a, 3))
	my := bruteMatches(a, y, enumerateAll(a, 3))
	if mx["4-0"] != "40" || my["4-0"] != "4-0" {
		t.Fatalf("normalizations: %q vs %q", mx["4-0"], my["4-0"])
	}

	// Equal owner AND equal drop mask must instead be legal (redundancy).
	legal := mustSet(t, a, []rules.Rule{
		{ID: "a", Owner: "shop", Priority: 3, Parts: []string{"4", "-", "[0-9]"}, DropParts: []int{1}},
		{ID: "b", Owner: "shop", Priority: 3, Parts: []string{"4", "-", "[0-9]"}, DropParts: []int{1}},
	})
	if cs := CheckConflicts(a, legal); len(cs) != 0 {
		t.Fatalf("identical rules with equal owner/normalization must publish: %+v", cs)
	}
}

// TestWitnessTieOrdering constructs several equally short shared inputs and
// checks the engine returns the minimum under the alphabet's declared order,
// including a non-digit character ordered before digits.
func TestWitnessTieOrdering(t *testing.T) {
	a := mustAlphabet(t, "#0123") // '#' sorts before digits
	// Both rules accept length 2: first char # or 0, second any of 0..3.
	x := mustCompile(t, a, rules.Rule{ID: "x", Owner: "o1", Priority: 1,
		Parts: []string{"[#-0]", "[0-3]"}})
	y := mustCompile(t, a, rules.Rule{ID: "y", Owner: "o2", Priority: 1,
		Parts: []string{"[#-0]", "[0-3]"}})

	w := IntersectionWitness(a, x, y)
	if w.Status != StatusFound || w.Input != "#0" {
		t.Fatalf("want lexicographic minimum #0, got %+v", w)
	}
	space := enumerateAll(a, 2)
	mx, my := bruteMatches(a, x, space), bruteMatches(a, y, space)
	shared := map[string]struct{}{}
	for s := range mx {
		if _, ok := my[s]; ok {
			shared[s] = struct{}{}
		}
	}
	want, _ := smallestIn(a, shared)
	if want != "#0" {
		t.Fatalf("brute minimum = %q", want)
	}

	// Length takes precedence over lexicographic order.
	short := mustCompile(t, a, rules.Rule{ID: "s", Owner: "o3", Priority: 1, Parts: []string{"#"}})
	long := mustCompile(t, a, rules.Rule{ID: "l", Owner: "o4", Priority: 1,
		Parts: []string{"[#-0]", "[0-3]"}, OptionalGroups: [][2]int{{1, 2}}}) // length-1 form "[#-0]" shares "#"
	w2 := IntersectionWitness(a, short, long)
	if w2.Input != "#" || w2.Length != 1 {
		t.Fatalf("want shortest witness #, got %+v", w2)
	}
}

// TestDifferenceWitnessesExhaustive checks loss/gain searches against full
// enumeration on a pair of version sets, including optional segments.
func TestDifferenceWitnessesExhaustive(t *testing.T) {
	a := mustAlphabet(t, "0123")
	oldV := mustSet(t, a, []rules.Rule{
		{ID: "old", Owner: "o1", Priority: 1, Parts: []string{"1", "[0-3]"}},
	})
	newV := mustSet(t, a, []rules.Rule{
		// Same prefix but requires a third optional-segment choice that drops
		// the old "10".."13" coverage partially, and adds length-3 coverage.
		{ID: "narrow", Owner: "o2", Priority: 1, Parts: []string{"1", "[0-2]"}},
		{ID: "long", Owner: "o3", Priority: 2,
			Parts:          []string{"2", "2", "[0-3]"},
			OptionalGroups: [][2]int{{1, 2}}}, // accepts "2[0-3]" and "22[0-3]"
	})
	space := enumerateAll(a, 3)
	oldLang := bruteSetMatches(a, oldV, space)
	newLang := bruteSetMatches(a, newV, space)

	loss := map[string]struct{}{}
	for s := range oldLang {
		if _, ok := newLang[s]; !ok {
			loss[s] = struct{}{}
		}
	}
	gain := map[string]struct{}{}
	for s := range newLang {
		if _, ok := oldLang[s]; !ok {
			gain[s] = struct{}{}
		}
	}

	gotLoss := LossWitness(a, oldV, newV, 0)
	wantLoss, haveLoss := smallestIn(a, loss)
	if haveLoss {
		if gotLoss.Status != StatusFound || gotLoss.Input != wantLoss {
			t.Fatalf("loss witness = %+v, brute want %q", gotLoss, wantLoss)
		}
	} else if gotLoss.Status != StatusNoneProven {
		t.Fatalf("loss should be none_proven, got %+v", gotLoss)
	}

	gotGain := GainWitness(a, oldV, newV, 0)
	wantGain, haveGain := smallestIn(a, gain)
	if haveGain {
		if gotGain.Status != StatusFound || gotGain.Input != wantGain {
			t.Fatalf("gain witness = %+v, brute want %q", gotGain, wantGain)
		}
	} else if gotGain.Status != StatusNoneProven {
		t.Fatalf("gain should be none_proven, got %+v", gotGain)
	}
}

// TestRandomizedExhaustiveCrossValidation generates many small random rule
// sets over a tiny alphabet and compares every symbolic answer with the
// answer obtained by enumerating the entire short-input universe.
func TestRandomizedExhaustiveCrossValidation(t *testing.T) {
	const iterations = 250
	const maxLen = 4
	rng := rand.New(rand.NewSource(20261204))
	a := mustAlphabet(t, "012#")
	space := enumerateAll(a, maxLen)

	tokens := []string{"0", "1", "2", "#", "[0-2]", "[1-#]", "[0-#]"}
	owners := []string{"shop", "desk", "hq"}

	genRule := func(id int, samePriority bool) rules.Rule {
		n := 1 + rng.Intn(maxLen)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = tokens[rng.Intn(len(tokens))]
		}
		r := rules.Rule{
			ID:    ruleID(id),
			Owner: owners[rng.Intn(len(owners))],
			Parts: parts,
		}
		if samePriority {
			r.Priority = 7
		} else {
			r.Priority = rng.Intn(4)
		}
		// Each literal separator position has an independent chance of being
		// declared droppable; ranges are never valid drop targets.
		for i, p := range parts {
			if len(p) == 1 && rng.Intn(2) == 0 {
				r.DropParts = append(r.DropParts, i)
			}
		}
		// Possibly make one contiguous segment optional.
		if n >= 2 && rng.Intn(2) == 0 {
			start := rng.Intn(n - 1)
			end := start + 1 + rng.Intn(n-start-1)
			r.OptionalGroups = [][2]int{{start, end}}
		}
		return r
	}

	for iter := 0; iter < iterations; iter++ {
		k := 2 + rng.Intn(4)
		rs := make([]rules.Rule, 0, k)
		for i := 0; i < k; i++ {
			rs = append(rs, genRule(i, rng.Intn(2) == 0))
		}
		v, err := rules.BuildSet(a, rs)
		if err != nil {
			continue // malformed random rules are simply skipped
		}

		// 1. Pairwise intersection witnesses.
		compiled := v.Rules
		lang := make([]map[string]string, len(compiled))
		for i, cr := range compiled {
			lang[i] = bruteMatches(a, cr, space)
		}
		for i := 0; i < len(compiled); i++ {
			for j := i + 1; j < len(compiled); j++ {
				w := IntersectionWitness(a, compiled[i], compiled[j])
				shared := map[string]struct{}{}
				for s, ni := range lang[i] {
					if nj, ok := lang[j][s]; ok {
						_ = ni
						_ = nj
						shared[s] = struct{}{}
					}
				}
				want, have := smallestIn(a, shared)
				if have && (w.Status != StatusFound || w.Input != want) {
					t.Fatalf("iter %d pair %s/%s: witness %+v, brute %q", iter, compiled[i].ID, compiled[j].ID, w, want)
				}
				if !have && w.Status != StatusNoneProven {
					t.Fatalf("iter %d pair %s/%s: false witness %+v", iter, compiled[i].ID, compiled[j].ID, w)
				}
			}
		}

		// 2. Conflict detection, including normalization divergence.
		conflicts := CheckConflicts(a, v)
		bruteConflict := map[string]struct{}{}
		for i := 0; i < len(compiled); i++ {
			for j := i + 1; j < len(compiled); j++ {
				if compiled[i].Priority != compiled[j].Priority {
					continue
				}
				for s, ni := range lang[i] {
					nj, ok := lang[j][s]
					if !ok {
						continue
					}
					if compiled[i].Owner != compiled[j].Owner || ni != nj {
						bruteConflict[s] = struct{}{}
					}
				}
			}
		}
		wantConflict, haveConflict := smallestIn(a, bruteConflict)
		if haveConflict {
			if len(conflicts) == 0 || conflicts[0].Witness.Input != wantConflict {
				t.Fatalf("iter %d: conflicts=%+v brute minimum=%q set=%v", iter, conflicts, wantConflict, bruteConflict)
			}
		} else if len(conflicts) != 0 {
			t.Fatalf("iter %d: spurious conflicts %+v", iter, conflicts)
		}

		// 3. Every enumerated classification agrees with direct matching and
		// priority semantics.
		for _, s := range space {
			got, err := v.Classify(s)
			if err != nil {
				t.Fatalf("iter %d classify %q: %v", iter, s, err)
			}
			var wantOwner, wantRule, wantNorm string
			bestPri := 1 << 30
			for _, cr := range compiled {
				if norm, ok := bruteMatches(a, cr, []string{s})[s]; ok {
					if cr.Priority < bestPri || (cr.Priority == bestPri && cr.ID < wantRule) {
						bestPri, wantOwner, wantRule, wantNorm = cr.Priority, cr.Owner, cr.ID, norm
					}
				}
			}
			if wantRule == "" {
				if got.Matched {
					t.Fatalf("iter %d: %q should be unmatched, got %+v", iter, s, got)
				}
				continue
			}
			if !got.Matched || got.RuleID != wantRule || got.Owner != wantOwner || got.Normalized != wantNorm {
				t.Fatalf("iter %d: classify %q = %+v, want rule=%s owner=%s norm=%q", iter, s, got, wantRule, wantOwner, wantNorm)
			}
		}
	}
}

// TestDifferenceSubsetProvesNone covers the none_proven reviewable branch via
// an actual subset relationship.
func TestDifferenceSubsetProvesNone(t *testing.T) {
	a := mustAlphabet(t, "0123")
	oldV := mustSet(t, a, []rules.Rule{
		{ID: "wide", Owner: "o1", Priority: 1, Parts: []string{"[0-3]", "[0-3]"}},
	})
	newV := mustSet(t, a, []rules.Rule{
		// Strict subset plus an equal-owner redundant rule: no losses.
		{ID: "narrow", Owner: "o1", Priority: 1, Parts: []string{"[0-1]", "[0-3]"}},
		{ID: "wide", Owner: "o1", Priority: 1, Parts: []string{"[0-3]", "[0-3]"}},
	})
	if cs := CheckConflicts(a, newV); len(cs) != 0 {
		t.Fatalf("coverage with consistent rules must be legal: %+v", cs)
	}
	loss := LossWitness(a, oldV, newV, 0)
	if loss.Status != StatusNoneProven {
		t.Fatalf("want none_proven for subset, got %+v", loss)
	}
	space := enumerateAll(a, 2)
	oldLang := bruteSetMatches(a, oldV, space)
	newLang := bruteSetMatches(a, newV, space)
	for s := range oldLang {
		if _, ok := newLang[s]; !ok {
			t.Fatalf("brute force found loss %q missed by engine", s)
		}
	}
}

func ruleID(i int) string {
	return "r" + string(rune('a'+i)) + string(rune('a'+i))
}
