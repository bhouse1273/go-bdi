package agent

import (
	"fmt"

	"github.com/bhouse1273/chariot-ecosystem/services/go-chariot/chariot"
)

// Runtime abstracts the subset of the Chariot engine the agent needs. This lets us
// later swap in per-session runtimes while keeping tests lightweight.
type Runtime interface {
	EvalBool(src string, env map[string]any) (bool, error)
	EvalAny(src string, env map[string]any) (any, error)
}

// GlobalStore is an abstraction over a process-wide global symbol table.
// Implementation can expose TTL, provenance, etc. We start minimal.
type GlobalStore interface {
	Get(key string) (any, bool)
	Set(key string, val any)
	Keys(prefix string) []string
}

// chariotRuntime is a light adapter so we can keep using the existing
// chariot.Runtime while presenting a narrow interface to agent code.
type chariotRuntime struct{ rt *chariot.Runtime }

// WrapChariotRuntime builds the adapter.
func WrapChariotRuntime(r *chariot.Runtime) Runtime { return chariotRuntime{rt: r} }

// EvalBool executes the source and coerces the last Value to bool.
func (c chariotRuntime) EvalBool(src string, env map[string]any) (bool, error) {
	v, err := c.execWithEnv(src, env)
	if err != nil {
		return false, err
	}
	b, ok := v.(chariot.Bool)
	if !ok {
		return false, fmt.Errorf("expected bool result, got %T", v)
	}
	return bool(b), nil
}

// EvalAny returns the raw Chariot Value (unwrapped). For now we just return it directly;
// agent code treats it as any.
func (c chariotRuntime) EvalAny(src string, env map[string]any) (any, error) {
	v, err := c.execWithEnv(src, env)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// execWithEnv executes code using a temporary scope seeded with provided env
// bindings (converted into Chariot Values where possible). For the initial
// pass we only map primitive Go types; richer mapping can be added later.
func (c chariotRuntime) execWithEnv(src string, env map[string]any) (chariot.Value, error) {
	if len(env) == 0 {
		return c.rt.ExecProgram(src)
	}
	vars := make(map[string]chariot.Value, len(env))
	for k, v := range env {
		vars[k] = hostToChariotValue(v)
	}
	return c.rt.ExecuteWithVariables(src, vars)
}

// hostToChariotValue performs a shallow conversion of common Go primitives
// to Chariot Value implementations. Anything unknown is stringified.
func hostToChariotValue(v any) chariot.Value {
	switch x := v.(type) {
	case nil:
		return chariot.DBNull
	case bool:
		return chariot.Bool(x)
	case int:
		return chariot.Number(x)
	case int64:
		return chariot.Number(x)
	case float64:
		return chariot.Number(x)
	case float32:
		return chariot.Number(x)
	case string:
		return chariot.Str(x)
	default:
		return chariot.Str(fmt.Sprintf("%v", v))
	}
}

// (Future) AST-aware helpers (left as scaffolding)
// func (c chariotRuntime) EvalBoolAST(ast *chariot.Block, env map[string]any) (bool, error) { ... }
// func (c chariotRuntime) EvalAnyAST(ast *chariot.Block, env map[string]any) (any, error) { ... }

// Legacy WrapChariotEngine adapter removed (the engine type no longer exists in current API).
