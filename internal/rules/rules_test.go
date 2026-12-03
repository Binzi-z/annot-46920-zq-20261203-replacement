package rules

import (
	"strings"
	"testing"
)

func testAlphabet(t *testing.T, s string) *Alphabet {
	t.Helper()
	a, err := NewAlphabet(s)
	if err != nil {
		t.Fatalf("NewAlphabet(%q): %v", s, err)
	}
	return a
}

func TestCompileAndNormalizeSample(t *testing.T) {
	a := testAlphabet(t, "0123456789-#")
	r, err := Compile(a, Rule{
		ID: "shop", Priority: 20,
		Parts:     []string{"4", "[0-9]", "-", "[0-9]"},
		Owner:     "shop",
		DropParts: []int{2},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if r.PatternText != "4[0-9]-[0-9]" {
		t.Fatalf("pattern text = %q", r.PatternText)
	}
	c, err := BuildSet(a, []Rule{{
		ID: "shop", Priority: 20,
		Parts:     []string{"4", "[0-9]", "-", "[0-9]"},
		Owner:     "shop",
		DropParts: []int{2},
	}})
	if err != nil {
		t.Fatalf("BuildSet: %v", err)
	}
	c.ID = 1

	got, err := c.Classify("42-7")
	if err != nil || !got.Matched {
		t.Fatalf("Classify(42-7): matched=%v err=%v", got.Matched, err)
	}
	if got.Owner != "shop" || got.RuleID != "shop" || got.Normalized != "427" {
		t.Fatalf("unexpected classification: %+v", got)
	}

	miss, err := c.Classify("#4")
	if err != nil {
		t.Fatalf("Classify(#4): %v", err)
	}
	if miss.Matched {
		t.Fatalf("#4 must not match, got %+v", miss)
	}
}

func TestPatternLengthLimit(t *testing.T) {
	a := testAlphabet(t, "0123456789")
	// 13 range tokens serialize to 13*5 = 65 characters.
	tooLong := make([]string, 13)
	for i := range tooLong {
		tooLong[i] = "[0-9]"
	}
	if _, err := Compile(a, Rule{ID: "x", Owner: "o", Parts: tooLong}); err == nil {
		t.Fatal("expected 64-char limit error")
	}
	// 12 range tokens (60 chars) + 4 literals = exactly 64 characters.
	ok := make([]string, 0, 16)
	for i := 0; i < 12; i++ {
		ok = append(ok, "[0-9]")
	}
	ok = append(ok, "0", "1", "2", "3")
	if _, err := Compile(a, Rule{ID: "x", Owner: "o", Parts: ok}); err != nil {
		t.Fatalf("64-char pattern should be accepted: %v", err)
	}
}

func TestSeparatorValidation(t *testing.T) {
	a := testAlphabet(t, "0123456789-")
	_, err := Compile(a, Rule{
		ID: "x", Owner: "o", Parts: []string{"[0-9]", "-"}, DropParts: []int{0},
	})
	if err == nil || !strings.Contains(err.Error(), "separator") {
		t.Fatalf("range part must not be droppable, got %v", err)
	}
	if _, err := Compile(a, Rule{
		ID: "x", Owner: "o", Parts: []string{"[0-9]", "-"}, DropParts: []int{4},
	}); err == nil {
		t.Fatal("out-of-range drop index must be rejected")
	}
}

func TestOptionalGroupsExpand(t *testing.T) {
	a := testAlphabet(t, "0123")
	r, err := Compile(a, Rule{
		ID: "ext", Owner: "store", Priority: 1,
		Parts:          []string{"1", "2", "[0-3]"},
		OptionalGroups: [][2]int{{1, 3}}, // "2[0-3]" may be absent
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	lengths := r.Lengths()
	if len(lengths) != 2 || lengths[0] != 1 || lengths[1] != 3 {
		t.Fatalf("lengths = %v, want [1 3]", lengths)
	}
	c, _ := BuildSet(a, []Rule{{
		ID: "ext", Owner: "store", Priority: 1,
		Parts:          []string{"1", "2", "[0-3]"},
		OptionalGroups: [][2]int{{1, 3}},
	}})
	for _, in := range []string{"1", "120", "123"} {
		got, err := c.Classify(in)
		if err != nil || !got.Matched {
			t.Fatalf("Classify(%q): %+v err=%v", in, got, err)
		}
	}
	for _, in := range []string{"12", "210", "124"} {
		got, _ := c.Classify(in)
		if got.Matched {
			t.Fatalf("%q must not match", in)
		}
	}
}

func TestQuestionSugar(t *testing.T) {
	a := testAlphabet(t, "0123") // no '?' in alphabet
	r, err := Compile(a, Rule{ID: "q", Owner: "o", Parts: []string{"1", "2?"}})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if len(r.Forms) != 2 {
		t.Fatalf("expected 2 forms, got %d", len(r.Forms))
	}
	c, _ := BuildSet(a, []Rule{{ID: "q", Owner: "o", Parts: []string{"1", "2?"}}})
	if got, _ := c.Classify("1"); !got.Matched {
		t.Fatal("1 should match with optional part absent")
	}
	if got, _ := c.Classify("12"); !got.Matched {
		t.Fatal("12 should match with optional part present")
	}
}

func TestPriorityWinner(t *testing.T) {
	a := testAlphabet(t, "0123456789")
	c, err := BuildSet(a, []Rule{
		{ID: "low", Owner: "generic", Priority: 10, Parts: []string{"[0-9]", "[0-9]"}},
		{ID: "high", Owner: "vip", Priority: 5, Parts: []string{"4", "[0-9]"}},
	})
	if err != nil {
		t.Fatalf("BuildSet: %v", err)
	}
	got, _ := c.Classify("42")
	if got.Owner != "vip" || got.RuleID != "high" {
		t.Fatalf("priority override failed: %+v", got)
	}
	got, _ = c.Classify("19")
	if got.Owner != "generic" {
		t.Fatalf("fallback failed: %+v", got)
	}
}

func TestAlphabetValidation(t *testing.T) {
	if _, err := NewAlphabet("010"); err == nil {
		t.Fatal("duplicate chars must be rejected")
	}
	if _, err := NewAlphabet(""); err == nil {
		t.Fatal("empty alphabet must be rejected")
	}
	a := testAlphabet(t, "#01")
	if !a.Less("#", "0") {
		t.Fatal("declaration order must define lexicographic order")
	}
	if !a.Less("0", "00") {
		t.Fatal("shorter strings sort first")
	}
}
