// Package store holds immutable rule-set versions and provides atomic
// publication. Versions are never mutated in place: a publish first builds and
// fully validates a candidate snapshot under no write lock, and only on
// success appends it and swaps the current pointer. A failed publish therefore
// cannot affect requests still reading any previously published version.
package store

import (
	"fmt"
	"sync"

	"example.com/feedback/task-46920/internal/engine"
	"example.com/feedback/task-46920/internal/rules"
)

// Preview is the reviewable result of validating a candidate set against the
// currently published version, without publishing anything.
type Preview struct {
	Valid       bool              `json:"valid"`
	Conflicts   []engine.Conflict `json:"conflicts,omitempty"`
	RuleCount   int               `json:"ruleCount"`
	LossWitness engine.Witness    `json:"lossWitness"`
	GainWitness engine.Witness    `json:"gainWitness"`
	CurrentID   int64             `json:"currentVersionId"`
}

// PublishError carries the conflict report back to callers; the store is left
// untouched whenever it is returned.
type PublishError struct {
	Conflicts []engine.Conflict
}

func (e *PublishError) Error() string {
	if len(e.Conflicts) == 0 {
		return "publication rejected"
	}
	c := e.Conflicts[0]
	return fmt.Sprintf("publication rejected: rules %q and %q conflict on input %q", c.RuleA, c.RuleB, c.Witness.Input)
}

// Store is a concurrency-safe, in-memory version registry.
type Store struct {
	mu       sync.RWMutex
	alpha    *rules.Alphabet
	versions map[int64]*rules.Version
	order    []int64
	current  int64 // 0 means nothing published yet
	nextID   int64
}

// New creates an empty store bound to one fixed finite alphabet.
func New(a *rules.Alphabet) *Store {
	return &Store{alpha: a, versions: make(map[int64]*rules.Version), nextID: 1}
}

// Alphabet exposes the service alphabet.
func (s *Store) Alphabet() *rules.Alphabet { return s.alpha }

// Preview builds and validates a candidate set against the current version.
// It never mutates the store.
func (s *Store) Preview(rs []rules.Rule, budget int64) (*Preview, error) {
	s.mu.RLock()
	old := s.versions[s.current]
	currentID := s.current
	s.mu.RUnlock()

	candidate, err := rules.BuildSet(s.alpha, rs)
	if err != nil {
		return nil, err
	}
	conflicts := engine.CheckConflicts(s.alpha, candidate)
	p := &Preview{
		Valid:     len(conflicts) == 0,
		Conflicts: conflicts,
		RuleCount: len(candidate.Rules),
		CurrentID: currentID,
	}
	if old != nil {
		p.LossWitness = engine.LossWitness(s.alpha, old, candidate, budget)
		p.GainWitness = engine.GainWitness(s.alpha, old, candidate, budget)
	} else {
		p.LossWitness = engine.Witness{Status: engine.StatusNoneProven,
			Detail: "no previously published version exists, so no regression is possible"}
		p.GainWitness = engine.Witness{Status: engine.StatusNoneProven,
			Detail: "no previously published version exists; every accepted input is new coverage"}
	}
	return p, nil
}

// Publish atomically validates and publishes a candidate set. On conflict the
// returned *PublishError explains the rejection and the store is unchanged.
func (s *Store) Publish(rs []rules.Rule, note string, budget int64) (*rules.Version, *Preview, error) {
	// Heavy validation happens without holding the write lock.
	preview, err := s.Preview(rs, budget)
	if err != nil {
		return nil, nil, err
	}
	if !preview.Valid {
		return nil, preview, &PublishError{Conflicts: preview.Conflicts}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Re-build under the lock so the snapshot registered is the exact one
	// validated; BuildSet is pure and cannot fail twice with different output.
	candidate, err := rules.BuildSet(s.alpha, rs)
	if err != nil {
		return nil, nil, err
	}
	id := s.nextID
	s.nextID++
	candidate.ID = id
	candidate.Note = note
	s.versions[id] = candidate
	s.order = append(s.order, id)
	s.current = id
	published := candidate
	return published, preview, nil
}

// Current returns the most recently published version, or nil.
func (s *Store) Current() *rules.Version {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.versions[s.current]
}

// Version fetches an immutable snapshot by id.
func (s *Store) Version(id int64) (*rules.Version, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.versions[id]
	return v, ok
}

// Versions lists published version ids in publication order.
func (s *Store) Versions() []int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]int64(nil), s.order...)
	return out
}
