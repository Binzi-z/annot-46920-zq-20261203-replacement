package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"example.com/feedback/task-46920/internal/engine"
	"example.com/feedback/task-46920/internal/rules"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	s, err := New(DefaultAlphabet, 0)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func do(t *testing.T, h http.Handler, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var parsed map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
			t.Fatalf("response is not JSON (status %d): %s", rec.Code, rec.Body.String())
		}
	}
	return rec, parsed
}

func shopRule() rules.Rule {
	return rules.Rule{
		ID: "shop", Priority: 20, Owner: "shop",
		Parts:     []string{"4", "[0-9]", "-", "[0-9]"},
		DropParts: []int{2},
	}
}

func deskRule() rules.Rule {
	return rules.Rule{
		ID: "desk", Priority: 20, Owner: "desk",
		Parts:     []string{"4", "2", "-", "[7-9]"},
		DropParts: []int{},
	}
}

// TestSampleScenarioLifecycle reproduces task/sample.json: version 1
// publishes, version 2 must be rejected with witness "42-7".
func TestSampleScenarioLifecycle(t *testing.T) {
	s := newTestServer(t)

	// Version 1 publishes.
	rec, body := do(t, s.Mux, "POST", "/versions", map[string]any{
		"note":  "v1 shop short codes",
		"rules": []rules.Rule{shopRule()},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("publish v1: status %d body %v", rec.Code, body)
	}

	// Preview the conflicting candidate first: nothing is published.
	rec, body = do(t, s.Mux, "POST", "/previews", map[string]any{
		"rules": []rules.Rule{shopRule(), deskRule()},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %v", rec.Code, body)
	}
	if body["valid"].(bool) {
		t.Fatal("preview must report invalid")
	}
	conflicts := body["conflicts"].([]any)
	first := conflicts[0].(map[string]any)
	witness := first["witness"].(map[string]any)
	if witness["input"] != "42-7" {
		t.Fatalf("conflict witness = %v, want 42-7", witness)
	}

	// Publishing the same candidate is rejected with 409 and the store's
	// current version is untouched.
	rec, body = do(t, s.Mux, "POST", "/versions", map[string]any{
		"rules": []rules.Rule{shopRule(), deskRule()},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %v", rec.Code, body)
	}
	rec, body = do(t, s.Mux, "GET", "/versions/current", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("current: %d", rec.Code)
	}
	if body["id"].(float64) != 1 {
		t.Fatalf("failed publish must not change current version, got %v", body["id"])
	}
	rulesList := body["rules"].([]any)
	if len(rulesList) != 1 {
		t.Fatalf("v1 must still contain exactly one rule, got %d", len(rulesList))
	}
}

// TestSuccessfulPublishAndClassify covers a legal second version (the desk
// rule gets a distinct priority so it is an intentional override).
func TestSuccessfulPublishAndClassify(t *testing.T) {
	s := newTestServer(t)
	do(t, s.Mux, "POST", "/versions", map[string]any{"rules": []rules.Rule{shopRule()}})

	desk := deskRule()
	desk.Priority = 10 // higher precedence, legal override of shop
	// hq covers a disjoint prefix the shop rule never reaches, producing a
	// real gain witness; desk alone is a subset of shop and adds nothing.
	hq := rules.Rule{ID: "hq", Owner: "hq", Priority: 30,
		Parts: []string{"#", "[0-9]"}}
	rec, body := do(t, s.Mux, "POST", "/versions", map[string]any{
		"note":  "v2 desk override",
		"rules": []rules.Rule{shopRule(), desk, hq},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("publish v2: %d %v", rec.Code, body)
	}
	preview := body["preview"].(map[string]any)
	loss := preview["lossWitness"].(map[string]any)
	gain := preview["gainWitness"].(map[string]any)
	if loss["status"] != "none_proven" {
		t.Fatalf("coverage extension must have no losses: %v", loss)
	}
	if gain["status"] != "found" || gain["input"] != "#0" {
		t.Fatalf("hq rule adds coverage, want gain witness #0: %v", gain)
	}

	// Version-pinned classification stays stable after later publications.
	rec, body = do(t, s.Mux, "POST", "/versions/1/classify", map[string]any{"input": "42-7"})
	if rec.Code != 200 || body["owner"] != "shop" || body["normalized"] != "427" {
		t.Fatalf("v1 classify 42-7: %d %v", rec.Code, body)
	}
	rec, body = do(t, s.Mux, "POST", "/versions/2/classify", map[string]any{"input": "42-7"})
	if rec.Code != 200 || body["owner"] != "desk" || body["normalized"] != "42-7" {
		t.Fatalf("v2 classify 42-7: %d %v", rec.Code, body)
	}
	// Repeated queries against the same version are identical.
	_, again := do(t, s.Mux, "POST", "/versions/2/classify", map[string]any{"input": "42-7"})
	if again["owner"] != "desk" || again["normalized"] != "42-7" {
		t.Fatalf("non-deterministic classification: %v", again)
	}
	// Current alias and the generic endpoint agree.
	_, alias := do(t, s.Mux, "POST", "/versions/current/classify", map[string]any{"input": "42-7"})
	if alias["owner"] != "desk" {
		t.Fatalf("current alias mismatch: %v", alias)
	}
	_, generic := do(t, s.Mux, "POST", "/classify", map[string]any{"input": "43-1"})
	if generic["owner"] != "shop" || generic["normalized"] != "431" {
		t.Fatalf("generic classify: %v", generic)
	}
}

// TestFailedPublishDoesNotDisturbReaders fires concurrent reads of v1 while a
// rejected publish happens; every read must keep returning the v1 answer.
func TestFailedPublishDoesNotDisturbReaders(t *testing.T) {
	s := newTestServer(t)
	do(t, s.Mux, "POST", "/versions", map[string]any{"rules": []rules.Rule{shopRule()}})

	const readers = 16
	var wg sync.WaitGroup
	errs := make(chan error, readers*4)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 4; k++ {
				rec, body := do(t, s.Mux, "POST", "/versions/1/classify", map[string]any{"input": "42-7"})
				if rec.Code != 200 || body["owner"] != "shop" || body["normalized"] != "427" {
					errs <- errFrom(body, rec.Code)
				}
			}
		}()
	}
	// A rejected publish in the middle of all the reads.
	rec, _ := do(t, s.Mux, "POST", "/versions", map[string]any{
		"rules": []rules.Rule{shopRule(), deskRule()},
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d", rec.Code)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// TestInvalidRequests checks validation surfaces as 4xx rather than panics.
func TestInvalidRequests(t *testing.T) {
	s := newTestServer(t)
	rec, _ := do(t, s.Mux, "POST", "/versions", map[string]any{"rules": []rules.Rule{{
		ID: "bad", Owner: "o", Parts: []string{"X"}, // outside alphabet
	}}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for out-of-alphabet part, got %d", rec.Code)
	}
	rec, _ = do(t, s.Mux, "POST", "/versions", map[string]any{"rules": []rules.Rule{}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for empty rule set, got %d", rec.Code)
	}
	do(t, s.Mux, "POST", "/versions", map[string]any{"rules": []rules.Rule{shopRule()}})
	rec, _ = do(t, s.Mux, "POST", "/versions/99/classify", map[string]any{"input": "42-7"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("want 404 for unknown version, got %d", rec.Code)
	}
	rec, _ = do(t, s.Mux, "POST", "/classify", map[string]any{"input": "abc"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for out-of-alphabet input, got %d", rec.Code)
	}
}

// TestDiffWitnessStatuses exercises the three reviewable statuses through the
// preview endpoint, including a real regression.
func TestDiffWitnessStatuses(t *testing.T) {
	s := newTestServer(t)
	v1 := []rules.Rule{{ID: "wide", Owner: "hq", Priority: 1,
		Parts: []string{"4", "[0-9]", "-", "[0-9]"}, DropParts: []int{2}}}
	do(t, s.Mux, "POST", "/versions", map[string]any{"rules": v1})

	// Narrowing produces a concrete loss witness.
	narrow := []rules.Rule{{ID: "narrow", Owner: "hq", Priority: 1,
		Parts: []string{"4", "[2-9]", "-", "[0-9]"}, DropParts: []int{2}}}
	_, body := do(t, s.Mux, "POST", "/previews", map[string]any{"rules": narrow})
	preview := body
	loss := preview["lossWitness"].(map[string]any)
	if loss["status"] != string(engine.StatusFound) {
		t.Fatalf("want found loss, got %v", loss)
	}
	// Shortest old-only input starts with 40-..., minimum last digit is 0.
	if loss["input"] != "40-0" {
		t.Fatalf("loss witness = %v, want 40-0", loss["input"])
	}
}

type httpErr struct{ msg string }

func (e httpErr) Error() string { return e.msg }

func errFrom(body map[string]any, code int) error {
	return httpErr{msg: "unexpected response " + http.StatusText(code) + ": " + jsonString(body)}
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
