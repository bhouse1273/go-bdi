Reading current runtime.go to tailor optimization advice to existing wrapper state. 

Read [](file:///Users/williamhouse/go/src/github.com/bhouse1273/go-bdi/cmd/internal/agent/runtime.go)

Great point—and worth baking into the design now so you can “pay once” for interpretation and go fast on the hot path. Here’s a structured way to leverage direct closure invocation inside Chariot while keeping the expressive DSL for the flexible bits.

## 1. Partition Use Cases

High-frequency, structurally stable expressions (plan triggers, guards, wait conditions that follow a handful of patterns):
- Optimize with compiled closures / direct function calls.

Low-frequency or dynamic (user-provided, per-session scripts, experimentation):
- Keep evaluating source strings.

## 2. Fast Path Strategy

Layered evaluation pipeline:

1. Lookup: Is this expression already compiled? If yes → invoke compiled closure.
2. Pattern match: Does it match a recognized micro-pattern (e.g., `bigger(belief("X"), N)`, `smaller(...)`, `equal(belief("A"), belief("B"))`)? → build compiled form and cache.
3. Fallback: Interpret via `EvalProgram` / `EvalAny`.

Cache key: raw expression string (plus maybe normalized whitespace).

Eviction: simple LRU of, say, 512 entries (conditions are usually small in BDI systems).

## 3. Compiled Form Concept

Define a tiny IR:

```go
type ArgResolver func(env map[string]any) (any, error)

type CompiledExpr struct {
    Fn   func(args ...any) (any, error) // direct Chariot primitive
    Args []ArgResolver
    AsBool bool  // whether caller expects bool
}
```

Arg resolvers handle:
- belief("env.temp") → lookup in belief snapshot (cached map from last tick)
- literal numbers / strings
- nested simple function calls (optional)

Execution:

```go
func (ce *CompiledExpr) Eval(env map[string]any) (any, error) {
    vals := make([]any, len(ce.Args))
    for i, r := range ce.Args {
        v, err := r(env); if err != nil { return nil, err }
        vals[i] = v
    }
    return ce.Fn(vals...)
}
```

## 4. Accessing Primitive Closures

You mentioned: `return rt.funcs["equal"](args...)`.

If `rt.funcs` is unexported inside Chariot, provide accessor(s):

```go
// In chariot package
func (r *Runtime) GetFunc(name string) (func(args ...any) (any, error), bool)
```

Then your adapter’s `chariotRuntime` can expose:

```go
func (c chariotRuntime) Direct(name string, args ...any) (any, error) {
    fn, ok := c.eng.GetFunc(name)
    if !ok { return nil, fmt.Errorf("unknown func %s", name) }
    return fn(args...)
}
```

Extend your `Runtime` interface (optionally via another interface) for code that wants the fast path:

```go
type DirectInvoker interface {
    Direct(name string, args ...any) (any, error)
}
```

Use type assertion where available; fall back if not.

## 5. Pattern Matching Examples

Regex / hand parser for simple forms:

Pattern: `bigger(belief("env.temp"), 25)`
- Fn = direct("bigger")
- ArgResolvers:
  1. belief resolver for key env.temp
  2. literal number 25

You can support a small starter set:
- bigger(belief("X"), NUMBER)
- smaller(...)
- equal(belief("A"), belief("B"))
- and(EXPR, EXPR) (only if both subexpr compile)
- not(EXPR)

If parse fails or function unknown → fallback.

## 6. Belief Access Optimization

Since `env` you pass to `EvalBool` includes `bb: snapshot`, ArgResolver could capture a pointer to snapshot map to avoid repeatedly copying. Refresh snapshot once per tick:

- Before option generation + filtering + intention stepping: `a.cachedSnapshot = a.bb.Snapshot()`.
- Resolvers read from `a.cachedSnapshot`.

## 7. Short-Circuit Semantics

Interpreter probably implements short-circuit for `and` / `or`. If you inline them via direct closures and they are eager, you’d change semantics. Choices:

- Keep `and` / `or` interpreted until you implement a lazy compiled form:
  - Represent them as a special `CompiledExpr` with left/right `CompiledExpr` and conditional evaluation.

## 8. Error & Type Handling

Primitive closures may expect typed args (float64, string). So ensure ArgResolver coerces consistently with interpreter rules:
- Missing belief → maybe returns nil then primitive returns false or error (define policy).
- Type mismatch → mimic interpreter’s error text where possible.

## 9. Integration Points

Places to adopt compiled evaluation in your agent loop:

- Plan selection (`selectPlanForDesire`)
- Filtering satisfaction checks (`d.Phi`)
- WaitFor conditions
- DropCond

Wrap each call site with something like:

```go
val, _ := a.condCache.EvalBool(expr, a.view()) // condCache handles compile+execute
```

## 10. Condition Cache Sketch

```go
type ConditionCache struct {
    mu sync.RWMutex
    m  map[string]*CompiledExpr
    rt DirectInvoker
}

func (c *ConditionCache) EvalBool(expr string, env map[string]any) (bool, error) {
    c.mu.RLock()
    ce := c.m[expr]
    c.mu.RUnlock()

    if ce == nil {
        compiled, err := c.compile(expr)
        if err != nil {
            // fallback: interpreter path
            anyVal, ferr := c.rt.Direct(\"eval_bool_fallback\", expr, env) // or use Runtime.EvalBool
            return coerceBool(anyVal), ferr
        }
        c.mu.Lock(); c.m[expr] = compiled; c.mu.Unlock()
        ce = compiled
    }
    out, err := ce.Eval(env)
    if err != nil { return false, err }
    return coerceBool(out), nil
}
```

## 11. When to Compile

Option A: Lazy on first use (simplest).  
Option B: Precompile when plan added: store compiled trigger / guard / step conditions directly in `Plan`.  
Option C: Precompile on agent start from a list of candidate expressions (if config-driven).

Start with lazy.

## 12. Benchmarks

Add a simple micro-benchmark later:

- N = 1e5 evaluations of typical condition with:
  - Full interpreter
  - Compiled closure
Measure ns/op, allocations.

Target: Should cut overhead by eliminating parse/tokenize, environment building, dynamic dispatch per call.

## 13. Safety & Evolution

- Keep both paths active until confidence builds.
- Feature flag in `AgentConfig`: `EnableCompiledConditions bool`.
- Log first 3 compile failures at INFO then suppress.

## 14. Don’t Over-Optimize Prematurely

Focus initial compiling on 2–3 most common patterns (comparisons). Expand only if profiler shows >15–20% time in interpreter.

## 15. Future: Partial Evaluation

If an expression embeds constants + stable subexpressions, precompute them. Example:
`and(bigger(belief("env.temp"), 25), smaller(belief("env.temp"), 30))`
- Parse once, reuse both resolvers for env.temp (avoid duplicate lookups).

## 16. Edge Cases

- Belief removed mid-tick (snapshot prevents inconsistency).
- Belief changes during long evaluation (keep tick snapshot semantics).
- Expression referencing function with side effects: mark such functions “no-compile” via metadata inside runtime’s function registry.

## Concrete Minimal Next Step (If You Want Implementation)

1. Add `DirectInvoker` interface + `Direct` method to `chariotRuntime` (requires accessor in Chariot).
2. Implement `condition_cache.go` with:
   - Small parser for simple forms (hand-split on parentheses & commas).
   - Cache map + compile logic.
3. Replace `runtime.EvalBool` calls in agent with wrapper using cache.

I can implement a minimal `condition_cache.go` (supporting `bigger(belief(\"x\"), N)` and `smaller(...)`) as a starting point—just say “implement cache” and I’ll drop it in.

Want me to build that initial fast-path layer now? Let me know and I’ll proceed.