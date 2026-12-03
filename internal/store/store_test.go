package store

import (
	"errors"
	"testing"

	"example.com/feedback/task-46920/internal/engine"
	"example.com/feedback/task-46920/internal/rules"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	a, err := rules.NewAlphabet("0123456789-#")
	if err != nil {
		t.Fatal(err)
	}
	return New(a)
}

func shop() rules.Rule {
	return rules.Rule{ID: "shop", Owner: "shop", Priority: 20,
		Parts: []string{"4", "[0-9]", "-", "[0-9]"}, DropParts: []int{2}}
}

func desk() rules.Rule {
	return rules.Rule{ID: "desk", Owner: "desk", Priority: 20,
		Parts: []string{"4", "2", "-", "[7-9]"}}
}

func TestAtomicPublishAndImmutability(t *testing.T) {
	s := newStore(t)
	v1, _, err := s.Publish([]rules.Rule{shop()}, "first", 0)
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if v1.ID != 1 || s.Current().ID != 1 {
		t.Fatalf("unexpected current after first publish: %+v", s.Current())
	}

	// Failed publish leaves every existing snapshot and the current pointer
	// untouched.
	if _, _, err := s.Publish([]rules.Rule{shop(), desk()}, "bad", 0); err == nil {
		t.Fatal("conflicting publish must fail")
	} else {
		var pe *PublishError
		if !errors.As(err, &pe) || pe.Conflicts[0].Witness.Input != "42-7" {
			t.Fatalf("want PublishError with witness 42-7, got %v", err)
		}
	}
	if s.Current().ID != 1 {
		t.Fatalf("current changed after failed publish: %d", s.Current().ID)
	}
	if got := len(s.Versions()); got != 1 {
		t.Fatalf("failed publish must not append a version, got %d", got)
	}

	// The old snapshot is independently readable and stable after v2 lands.
	legalDesk := desk()
	legalDesk.Priority = 5
	v2, _, err := s.Publish([]rules.Rule{shop(), legalDesk}, "second", 0)
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	c1, err := v1.Classify("42-7")
	if err != nil || c1.Owner != "shop" || c1.Normalized != "427" {
		t.Fatalf("v1 snapshot changed: %+v err=%v", c1, err)
	}
	c2, err := v2.Classify("42-7")
	if err != nil || c2.Owner != "desk" {
		t.Fatalf("v2 classification: %+v err=%v", c2, err)
	}
	if ids := s.Versions(); len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("version order = %v", ids)
	}
	if _, ok := s.Version(99); ok {
		t.Fatal("unknown version must report not found")
	}
}

func TestPreviewDoesNotMutate(t *testing.T) {
	s := newStore(t)
	if _, _, err := s.Publish([]rules.Rule{shop()}, "", 0); err != nil {
		t.Fatal(err)
	}
	p, err := s.Preview([]rules.Rule{shop(), desk()}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.Valid || len(p.Conflicts) != 1 {
		t.Fatalf("preview = %+v", p)
	}
	if p.LossWitness.Status != engine.StatusNoneProven || p.GainWitness.Status != engine.StatusNoneProven {
		t.Fatalf("conflicting preview still computes diffs: %+v", p)
	}
	if len(s.Versions()) != 1 {
		t.Fatal("preview must never create a version")
	}
}

func TestMalformedSetRejected(t *testing.T) {
	s := newStore(t)
	if _, err := s.Preview(nil, 0); err == nil {
		t.Fatal("empty rule set must be rejected")
	}
	if _, _, err := s.Publish([]rules.Rule{{ID: "dup", Owner: "o", Parts: []string{"1"}},
		{ID: "dup", Owner: "o2", Parts: []string{"2"}}}, "", 0); err == nil {
		t.Fatal("duplicate ids must be rejected")
	}
}
