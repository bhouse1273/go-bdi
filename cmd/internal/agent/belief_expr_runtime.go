package agent

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// beliefExprRuntime decorates a Runtime, expanding occurrences of belief("some.key")
// into literal values sourced from the current BeliefBase snapshot prior to delegation.
// This implements Option A without modifying the Chariot core.
type beliefExprRuntime struct {
	inner Runtime
	bb    BeliefBase
}

var beliefCallRe = regexp.MustCompile(`belief\("([^"]+)"\)`) // matches belief("key")

// WrapWithBeliefExpansion returns a runtime that performs textual substitution of belief()
// calls with serialized literals at evaluation time.
func WrapWithBeliefExpansion(inner Runtime, bb BeliefBase) Runtime {
	return &beliefExprRuntime{inner: inner, bb: bb}
}

func (b *beliefExprRuntime) EvalBool(src string, env map[string]any) (bool, error) {
	return b.inner.EvalBool(b.expand(src), env)
}

func (b *beliefExprRuntime) EvalAny(src string, env map[string]any) (any, error) {
	return b.inner.EvalAny(b.expand(src), env)
}

func (b *beliefExprRuntime) expand(src string) string {
	if !strings.Contains(src, "belief(") {
		return src
	}
	snapshot := b.bb.Snapshot()
	out := beliefCallRe.ReplaceAllFunc([]byte(src), func(match []byte) []byte {
		groups := beliefCallRe.FindSubmatch(match)
		if len(groups) != 2 {
			return match
		}
		key := string(groups[1])
		bel, ok := snapshot[key]
		if !ok {
			return []byte("null")
		}
		switch bel.Value.Type {
		case "number":
			return sanitizeNumberLiteral(bel.Value.Raw)
		case "bool":
			raw := strings.ToLower(string(bel.Value.Raw))
			if raw == "true" {
				return []byte("true")
			}
			return []byte("false")
		case "string":
			return quoteJSONString(string(bel.Value.Raw))
		case "json":
			trimmed := bytes.TrimSpace(bel.Value.Raw)
			if len(trimmed) == 0 {
				return []byte("null")
			}
			if trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"' || (trimmed[0] >= '0' && trimmed[0] <= '9') || trimmed[0] == 't' || trimmed[0] == 'f' || trimmed[0] == 'n' {
				return trimmed
			}
			return quoteJSONString(string(trimmed))
		default:
			return quoteJSONString(string(bel.Value.Raw))
		}
	})
	return string(out)
}

var numRe = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\d*\.\d+)(?:[eE][+-]?\d+)?$`)

func sanitizeNumberLiteral(raw []byte) []byte {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return []byte("0")
	}
	if numRe.MatchString(s) {
		return []byte(s)
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return []byte(strconv.FormatFloat(f, 'f', -1, 64))
	}
	return []byte("0")
}

func quoteJSONString(s string) []byte {
	b, _ := json.Marshal(s)
	return b
}
