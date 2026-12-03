// Command demo runs an entirely offline, deterministic end-to-end exercise of
// the rule service: several hundred generated rules, a rejected publish, a
// legal coverage-changing publish with loss/gain witnesses, cross-version
// classification stability, a 10^12-scale symbolic intersection and an HTTP
// smoke test. No network ports are opened (httptest recorders only).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"example.com/feedback/task-46920/internal/engine"
	"example.com/feedback/task-46920/internal/httpapi"
	"example.com/feedback/task-46920/internal/rules"
	"example.com/feedback/task-46920/internal/store"
)

const alphabet = "0123456789-#"

func main() {
	fmt.Println("=== rule service offline demo ===")
	fmt.Printf("alphabet: %q\n\n", alphabet)
	a, err := rules.NewAlphabet(alphabet)
	must(err)
	rng := rand.New(rand.NewSource(20261204))
	st := store.New(a)

	// 1. Baseline: hundreds of partitioned rules plus generic overrides.
	baseline := generateBaseline(rng, 240)
	v1, preview, err := st.Publish(baseline, "baseline: 240 store short codes + generic fallback", engine.DefaultNodeBudget)
	must(err)
	fmt.Printf("[1] baseline published: version %d, %d rules\n", v1.ID, len(v1.Rules))
	fmt.Printf("    preview: conflicts=%d, loss=%s, gain=%s\n\n",
		len(preview.Conflicts), preview.LossWitness.Status, preview.GainWitness.Status)

	// 2. Rejected publish: a same-priority rival rule overlapping an existing
	//    specific rule with a different owner. The store must stay on v1.
	victimIdx := firstRuleWithDigitRange(baseline)
	victim := baseline[victimIdx]
	rival := rules.Rule{
		ID: "rival", Owner: "competitor", Priority: victim.Priority,
		Parts: append([]string(nil), victim.Parts...), DropParts: append([]int(nil), victim.DropParts...),
	}
	bad := append(append([]rules.Rule(nil), baseline...), rival)
	rejected, badPreview, err := st.Publish(bad, "must be rejected", engine.DefaultNodeBudget)
	if err == nil || rejected != nil {
		fatal("expected the conflicting publish to be rejected")
	}
	pubErr, ok := err.(*store.PublishError)
	if !ok {
		fatalf("expected *store.PublishError, got %T", err)
	}
	c := pubErr.Conflicts[0]
	fmt.Printf("[2] conflicting publish rejected: rules %q vs %q\n", c.RuleA, c.RuleB)
	fmt.Printf("    reason : %s\n", c.Reason)
	fmt.Printf("    witness: %q (len %d, smallest by length then alphabet order)\n", c.Witness.Input, c.Witness.Length)
	if cur := st.Current(); cur.ID != v1.ID {
		fatal("failed publish must not change the current version")
	}
	fmt.Printf("    current version is still %d; store state untouched\n\n", st.Current().ID)
	_ = badPreview

	// 3. Legal publish: the rival becomes an intentional higher-priority
	//    override, new prefixes add coverage, one specific rule is narrowed so
	//    a real regression witness must appear in the preview.
	override := rival
	override.Priority = victim.Priority - 5 // smaller number = higher precedence
	candidate := append(append([]rules.Rule(nil), baseline...), override)
	candidate = append(candidate, generateNewPrefixRules(260, 12)...)

	// Narrow the only length-6 rule: its minimum input "000000" falls out of
	// the new [5-9] last position and no shorter generic rule can cover it,
	// yielding a real loss witness.
	narrowed := baselineRuleByID(baseline, "long-6")
	narrowed.Parts = withNarrowedLastRange(narrowed.Parts, "5", "9")
	for i := range candidate {
		if candidate[i].ID == narrowed.ID {
			candidate[i] = narrowed
		}
	}
	preview2, err := st.Preview(candidate, engine.DefaultNodeBudget)
	must(err)
	if !preview2.Valid {
		fatalf("candidate with priority override must be valid: %v", preview2.Conflicts)
	}
	fmt.Printf("[3] legal candidate preview (%d rules)\n", preview2.RuleCount)
	fmt.Printf("    loss witness: status=%s", preview2.LossWitness.Status)
	if preview2.LossWitness.Status == engine.StatusFound {
		fmt.Printf(" input=%q — old version still matches, new version rejects", preview2.LossWitness.Input)
	}
	fmt.Println()
	fmt.Printf("    gain witness: status=%s", preview2.GainWitness.Status)
	if preview2.GainWitness.Status == engine.StatusFound {
		fmt.Printf(" input=%q — newly covered", preview2.GainWitness.Input)
	}
	fmt.Println()

	v2, _, err := st.Publish(candidate, "override + new stores + one narrowed rule", engine.DefaultNodeBudget)
	must(err)
	fmt.Printf("    published atomically as version %d\n\n", v2.ID)

	// 4. Cross-version classification: same inputs, pinned versions, repeated
	//    to prove per-version determinism and old-version stability.
	queryReport(a, v1, v2, baseline[10], narrowed)

	// 5. Symbolic answer on a 10^12 candidate space (far beyond enumeration).
	hugeSpaceDemo(a)

	// 6. The reviewable inconclusive branch when the node budget is too small.
	inc := engine.DifferenceWitness(a, v1, v2, 1)
	fmt.Printf("[6] budget-starved diff search: status=%s, nodes=%d\n", inc.Status, inc.Nodes)
	fmt.Printf("    detail: %s\n\n", inc.Detail)

	// 7. Real HTTP smoke test through the actual mux.
	httpSmokeTest()

	fmt.Println("=== demo completed successfully ===")
}

// generateBaseline builds n specific rules whose three literal leading parts
// form unique prefixes, so same-priority languages are disjoint regardless of
// their variable suffixes. A few generic low-priority rules intentionally
// cover the same inputs as legal overrides.
func generateBaseline(rng *rand.Rand, n int) []rules.Rule {
	out := make([]rules.Rule, 0, n+3)
	for i := 0; i < n; i++ {
		d0 := byte('0' + (i/100)%10)
		d1 := byte('0' + (i/10)%10)
		d2 := byte('0' + i%10)
		parts := []string{string(d0), string(d1), string(d2)}
		suffixLen := rng.Intn(3) // 0..2 variable digits
		for k := 0; k < suffixLen; k++ {
			if rng.Intn(3) == 0 {
				parts = append(parts, "-")
			} else {
				parts = append(parts, "[0-9]")
			}
		}
		var drops []int
		for idx, p := range parts {
			if p == "-" {
				drops = append(drops, idx)
			}
		}
		r := rules.Rule{
			ID:        fmt.Sprintf("store-%03d", i),
			Owner:     fmt.Sprintf("owner-%d", i%7),
			Priority:  10,
			Parts:     parts,
			DropParts: drops,
		}
		// Roughly a third of the rules carry a short optional extension.
		if suffixLen >= 2 && rng.Intn(3) == 0 {
			r.OptionalGroups = [][2]int{{len(parts) - 1, len(parts)}}
		}
		out = append(out, r)
	}
	out = append(out,
		// A length-6 specific rule: the generic fallbacks stop at length 5, so
		// narrowing it later produces a genuine, unfallbacked loss witness.
		rules.Rule{ID: "long-6", Owner: "owner-long", Priority: 10,
			Parts: []string{"[0-9]", "[0-9]", "[0-9]", "[0-9]", "[0-9]", "[0-9]"}},
		rules.Rule{ID: "generic-4", Owner: "generic", Priority: 20,
			Parts: []string{"[0-9]", "[0-9]", "[0-9]", "[0-9]"}},
		rules.Rule{ID: "generic-5", Owner: "generic", Priority: 20,
			Parts: []string{"[0-9]", "[0-9]", "[0-9]", "[0-9]", "[0-9]"}},
		rules.Rule{ID: "hash-desk", Owner: "generic", Priority: 20,
			Parts: []string{"#", "[0-9]", "[0-9]"}},
	)
	return out
}

// generateNewPrefixRules creates length-7 rules whose leading prefixes (90..)
// no baseline rule can reach: the baseline max length is 6, so every one of
// these is genuinely new coverage.
func generateNewPrefixRules(from, count int) []rules.Rule {
	out := make([]rules.Rule, 0, count)
	for i := 0; i < count; i++ {
		n := from + i
		d1 := byte('0' + (n/10)%10)
		d2 := byte('0' + n%10)
		out = append(out, rules.Rule{
			ID:       fmt.Sprintf("long7-%03d", n),
			Owner:    fmt.Sprintf("owner-new-%d", i%4),
			Priority: 10,
			// "9", two unique prefix digits, then four variable digits => 7.
			Parts: []string{"9", string(d1), string(d2), "[0-9]", "[0-9]", "[0-9]", "[0-9]"},
		})
	}
	return out
}

func queryReport(a *rules.Alphabet, v1, v2 *rules.Version, victim rules.Rule, narrowed rules.Rule) {
	fmt.Print("[4] cross-version classification\n")
	_ = narrowed // narrowing effects are exercised via the "000000" inputs below

	inputs := []string{
		minimumAccepted(a, mustCompile(a, victim)), // override changes the owner in v2
		"000000",  // loss witness family: matched in v1, rejected in v2
		"000005",  // still matched in both after narrowing
		"9600000", // gain witness: length-7 prefix only v2 can reach
		"#42", "000", "----",
	}
	matchedV1, matchedV2 := 0, 0
	for _, in := range inputs {
		c1, err := v1.Classify(in)
		must(err)
		c2, err := v2.Classify(in)
		must(err)
		// Repeating the same query must return the identical verdict.
		c1again, err := v1.Classify(in)
		must(err)
		if c1again.Matched != c1.Matched || c1again.RuleID != c1.RuleID || c1again.Normalized != c1.Normalized {
			fatalf("non-deterministic v1 classification for %q", in)
		}
		if c1.Matched {
			matchedV1++
		}
		if c2.Matched {
			matchedV2++
		}
		fmt.Printf("    %-6q v1: %-24s v2: %-24s\n", in, label(c1), label(c2))
	}
	fmt.Printf("    matched %d/%d inputs on v1, %d/%d on v2 (old version remains fully readable)\n\n",
		matchedV1, len(inputs), matchedV2, len(inputs))
}

func label(c rules.Classification) string {
	if !c.Matched {
		return "no match"
	}
	return fmt.Sprintf("%s -> %s (norm %q)", c.RuleID, c.Owner, c.Normalized)
}

func hugeSpaceDemo(a *rules.Alphabet) {
	const width = 12 // 12 range tokens serialize to 60 chars; language size 10^12
	mk := func(id, owner string, lastLo, lastHi byte) *rules.CompiledRule {
		parts := make([]string, width)
		for i := range parts {
			parts[i] = "[0-9]"
		}
		parts[width-1] = "[" + string(lastLo) + "-" + string(lastHi) + "]"
		return mustCompile(a, rules.Rule{ID: id, Owner: owner, Priority: 1, Parts: parts})
	}
	x := mk("long-a", "shop-a", '0', '7')
	y := mk("long-b", "shop-b", '7', '9')
	w := engine.IntersectionWitness(a, x, y)
	fmt.Printf("[5] %d-position max-length rules (candidate space 10^12, enumerated nowhere)\n", width)
	fmt.Printf("    intersection: status=%s witness-len=%d last-digit=%q (earlier positions take digit minimum 0)\n",
		w.Status, w.Length, w.Input[width-1])
	set := mustBuild(a, []rules.Rule{wireOf(x, "shop-a", '0', '7'), wireOf(y, "shop-b", '7', '9')})
	conflicts := engine.CheckConflicts(a, set)
	if len(conflicts) != 1 || len(conflicts[0].Witness.Input) != width || conflicts[0].Witness.Input[width-1] != '7' {
		fatalf("huge-space conflict check failed: %+v", conflicts)
	}
	fmt.Printf("    conflict check rejects publication with the same %d-char witness; nodes visited: %d\n\n", width, w.Nodes)
}

func httpSmokeTest() {
	srv, err := httpapi.New(alphabet, 0)
	must(err)
	// Drive the real mux through httptest recorders: no socket is opened, so
	// the demo stays fully offline even in sandboxed environments.
	post := func(path string, payload any) (int, map[string]any) {
		var buf bytes.Buffer
		must(json.NewEncoder(&buf).Encode(payload))
		req := httptest.NewRequest(http.MethodPost, path, &buf)
		rec := httptest.NewRecorder()
		srv.Mux.ServeHTTP(rec, req)
		var parsed map[string]any
		must(json.NewDecoder(rec.Body).Decode(&parsed))
		return rec.Code, parsed
	}

	body := map[string]any{
		"note": "http smoke",
		"rules": []rules.Rule{{
			ID: "shop", Owner: "shop", Priority: 20,
			Parts: []string{"4", "[0-9]", "-", "[0-9]"}, DropParts: []int{2},
		}},
	}
	code, _ := post("/versions", body)
	if code != http.StatusCreated {
		fatalf("HTTP publish status = %d", code)
	}
	code, cls := post("/classify", map[string]string{"input": "42-7"})
	if code != http.StatusOK || cls["owner"] != "shop" || cls["normalized"] != "427" {
		fatalf("HTTP classify failed: %d %v", code, cls)
	}
	code, rejected := post("/versions", map[string]any{"rules": []rules.Rule{
		body["rules"].([]rules.Rule)[0],
		{ID: "desk", Owner: "desk", Priority: 20, Parts: []string{"4", "2", "-", "[7-9]"}},
	}})
	if code != http.StatusConflict {
		fatalf("HTTP conflict status = %d, want 409", code)
	}
	preview, _ := rejected["preview"].(map[string]any)
	conflicts, _ := preview["conflicts"].([]any)
	first, _ := conflicts[0].(map[string]any)
	witness, _ := first["witness"].(map[string]any)
	fmt.Printf("[7] HTTP smoke (in-process, no socket): publish 201, classify owner=%s normalized=%v, conflict 409 witness=%v\n\n",
		cls["owner"], cls["normalized"], witness["input"])
}

// --- small deterministic helpers -------------------------------------------------

func hasDigitRange(parts []string) bool {
	for _, p := range parts {
		if p == "[0-9]" {
			return true
		}
	}
	return false
}

func firstRuleWithDigitRange(rs []rules.Rule) int {
	for i, r := range rs {
		if hasDigitRange(r.Parts) {
			return i
		}
	}
	fatal("generated baseline unexpectedly lacks a rule with a variable digit")
	return -1
}

func baselineRuleByID(rs []rules.Rule, id string) rules.Rule {
	for _, r := range rs {
		if r.ID == id {
			return r
		}
	}
	fatal("generated baseline unexpectedly lacks rule " + id)
	return rules.Rule{}
}

func withNarrowedLastRange(parts []string, lo, hi string) []string {
	out := append([]string(nil), parts...)
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] == "[0-9]" {
			out[i] = "[" + lo + "-" + hi + "]"
			return out
		}
	}
	return out
}

func minimumAccepted(a *rules.Alphabet, cr *rules.CompiledRule) string {
	form := cr.Forms[0] // forms are sorted by length then interval minima
	buf := make([]byte, len(form))
	for i, p := range form {
		buf[i] = a.Char(p.Lo)
	}
	return string(buf)
}

func mustCompile(a *rules.Alphabet, r rules.Rule) *rules.CompiledRule {
	cr, err := rules.Compile(a, r)
	must(err)
	return cr
}

func mustBuild(a *rules.Alphabet, rs []rules.Rule) *rules.Version {
	v, err := rules.BuildSet(a, rs)
	must(err)
	return v
}

func wireOf(cr *rules.CompiledRule, owner string, lastLo, lastHi byte) rules.Rule {
	const width = 12
	parts := make([]string, width)
	for i := range parts {
		parts[i] = "[0-9]"
	}
	parts[width-1] = "[" + string(lastLo) + "-" + string(lastHi) + "]"
	return rules.Rule{ID: cr.ID, Owner: owner, Priority: 1, Parts: parts}
}

func must(err error) {
	if err != nil {
		fatal(err.Error())
	}
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "demo failure: "+msg)
	os.Exit(1)
}

func fatalf(format string, args ...any) {
	if !strings.Contains(format, "%") {
		fatal(format)
	}
	fatal(fmt.Sprintf(format, args...))
}
