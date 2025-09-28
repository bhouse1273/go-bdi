package agent

import (
    "encoding/json"
    "time"
)

type BeliefValue struct {
    Type string          `json:"type"` // "string","number","bool","json"
    Raw  json.RawMessage `json:"raw"`
}

type Belief struct {
    Key         string        `json:"key"`
    Value       BeliefValue   `json:"value"`
    Confidence  float64       `json:"confidence"`
    Source      string        `json:"source"`
    At          time.Time     `json:"at"`
    TTL         time.Duration `json:"ttl"` // 0 = persistent
    Justifies   []string      `json:"justifies,omitempty"`
    SupportedBy []string      `json:"supported_by,omitempty"`
}

type BeliefQuery struct {
    KeyPrefix string
}

type BeliefBase interface {
    Upsert(b Belief)
    Get(key string) (Belief, bool)
    Delete(key string)
    Query(q BeliefQuery) []Belief
    SweepExpired(now time.Time)
    Snapshot() map[string]Belief
}

type memBB struct {
    m map[string]Belief
}

func NewMemBeliefBase() BeliefBase {
    return &memBB{m: map[string]Belief{}}
}

func (bb *memBB) Upsert(b Belief) { bb.m[b.Key] = b }

func (bb *memBB) Get(key string) (Belief, bool) {
    b, ok := bb.m[key]
    return b, ok
}

func (bb *memBB) Delete(key string) { delete(bb.m, key) }

func (bb *memBB) Query(q BeliefQuery) []Belief {
    out := []Belief{}
    for k, v := range bb.m {
        if q.KeyPrefix == "" || (len(k) >= len(q.KeyPrefix) && k[:len(q.KeyPrefix)] == q.KeyPrefix) {
            out = append(out, v)
        }
    }
    return out
}

func (bb *memBB) SweepExpired(now time.Time) {
    for k, v := range bb.m {
        if v.TTL > 0 && v.At.Add(v.TTL).Before(now) {
            delete(bb.m, k)
        }
    }
}

func (bb *memBB) Snapshot() map[string]Belief {
    cp := make(map[string]Belief, len(bb.m))
    for k, v := range bb.m {
        cp[k] = v
    }
    return cp
}
