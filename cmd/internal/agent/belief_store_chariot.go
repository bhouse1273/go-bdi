package agent

import (
	"strings"
	"time"
)

// ChariotTreeRuntime is an optional extension of Runtime exposing basic tree operations
// needed for persistence. We keep it minimal to avoid over-coupling; real implementation
// can be satisfied by a Chariot session runtime wrapper.
type ChariotTreeRuntime interface {
	Runtime
	TreeGet(path string) (any, bool, error)
	TreeSet(path string, val any) error
	TreeList(path string) ([]string, error)
}

// PersistConfig controls which beliefs are written through to the tree runtime.
type PersistConfig struct {
	Subtree        string        // root path, e.g. "/beliefs"
	Prefixes       []string      // belief key prefixes to persist; empty = none
	WriteBackDelay time.Duration // 0 = write-through
}

// chariotBeliefStore wraps an in-memory BeliefBase and mirrors selected beliefs into
// a Chariot tree. Currently only write-through is implemented (delay=0). Future: batching.
type chariotBeliefStore struct {
	inner BeliefBase
	rt    ChariotTreeRuntime
	cfg   PersistConfig
}

func NewChariotBeliefStore(inner BeliefBase, rt ChariotTreeRuntime, cfg PersistConfig) BeliefBase {
	// Normalize subtree
	if cfg.Subtree == "" {
		cfg.Subtree = "/beliefs"
	}
	return &chariotBeliefStore{inner: inner, rt: rt, cfg: cfg}
}

func (s *chariotBeliefStore) shouldPersist(key string) bool {
	if len(s.cfg.Prefixes) == 0 {
		return false
	}
	for _, p := range s.cfg.Prefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// mapBeliefPath derives a tree path for a belief key.
func (s *chariotBeliefStore) mapBeliefPath(key string) string {
	// Simple: /beliefs/<key> with dots turned into '/'
	k := strings.ReplaceAll(key, ".", "/")
	return strings.TrimRight(s.cfg.Subtree, "/") + "/" + k
}

// BeliefBase interface delegation + persistence
func (s *chariotBeliefStore) Upsert(b Belief) {
	s.inner.Upsert(b)
	if !s.shouldPersist(b.Key) {
		return
	}
	if s.cfg.WriteBackDelay == 0 {
		// write-through: store serialized representation
		// For now we store a lightweight map; a real impl might marshal JSON
		_ = s.rt.TreeSet(s.mapBeliefPath(b.Key), map[string]any{
			"value":      b.Value.Raw,
			"type":       b.Value.Type,
			"confidence": b.Confidence,
			"source":     b.Source,
			"at":         b.At.UnixNano(),
			"ttl":        b.TTL.Nanoseconds(),
		})
	} else {
		// TODO: implement write-back buffering
	}
}

func (s *chariotBeliefStore) Get(key string) (Belief, bool) { return s.inner.Get(key) }
func (s *chariotBeliefStore) Delete(key string)             { s.inner.Delete(key) }
func (s *chariotBeliefStore) Query(q BeliefQuery) []Belief  { return s.inner.Query(q) }
func (s *chariotBeliefStore) SweepExpired(now time.Time)    { s.inner.SweepExpired(now) }
func (s *chariotBeliefStore) Snapshot() map[string]Belief   { return s.inner.Snapshot() }

// Bootstrap is a placeholder: would scan subtree and hydrate beliefs.
func (s *chariotBeliefStore) Bootstrap() error { return nil }
