# go-bdi
Go implementation of a BDI agent using NSQ + Chariot.

## Minimal Chariot Initialization (Non-REST Usage)

When embedding Chariot solely for evaluation / tree persistence (without starting the full REST service) the BDI agent still requires a subset of the platform to be initialized:

1. Config package (env var binding for CHARIOT_* values)
2. Vault client (for any secrets backing DB / runtime functions)
3. A `SessionManager` and one long-lived `Session` (the Chariot runtime lives inside a session)
4. Extraction of the underlying `*chariot.Runtime` used by the agent adapter

The helper `agent.InitChariotSession(userID, token)` performs those steps and returns an `agent.Runtime` adapter plus the raw session (if you need advanced access) and a cleanup function.

Example (see `cmd/roomagent/main.go`):

```go
rt, sess, cleanup, err := agent.InitChariotSession("agent.alpha", "")
if err != nil { log.Fatal(err) }
defer cleanup()
bb := agent.NewMemBeliefBase()
a  := agent.New(agent.AgentConfig{ID: "agent.alpha", TickInterval: 200*time.Millisecond}, bb, rt)
```

Environment overrides (via `kissflag` in the Chariot configs package) work the same as in the service binary; set `CHARIOT_TIMEOUT`, `CHARIOT_BOOTSTRAP`, etc., before execution if desired.

If a future Chariot release exposes a direct accessor (e.g. `session.Runtime()`), the reflective extraction inside `InitChariotSession` will automatically use it. If internal layout changes and runtime extraction fails you'll receive a descriptive error prompting an update.

## Roadmap (Selected)

- Condition compilation cache (fast-path common guard/comparison expressions)
- Belief persistence bootstrap from Chariot tree
- Write-back (batched) belief persistence mode
- Optional global store for cross-agent shared variables

## Belief Access from Chariot Plans

You can reference belief values inside plan Trigger / Guard / WaitFor expressions in multiple ways. Each approach trades off portability, performance, and coupling.

### Option A: Expression Pre-Expansion (Current Default)
`belief("env.temp")` is replaced textually with a JSON-literal of the current belief value just before evaluation (see `belief_expr_runtime.go`).

Pros:
- Zero changes to Chariot core; no runtime primitive required.
- Snapshot consistency within a single expression.
- Works with existing plan strings immediately.

Cons:
- Only supports simple string literal keys.
- Expands every evaluation (can be cached later if hot).
- Not visible inside raw Chariot REPL since expansion happens outside.

### Option B: Global Map Injection
Expose all beliefs as a Chariot global object `beliefs` and use a getter: `bigger(getAttribute(beliefs, "env.temp"), 25)`.

Pros:
- No regex substitution; runtime lookup inside engine.
- Natural for introspection functions (iterate keys, etc.).

Cons:
- Requires adding the object to the runtime global scope (needs an exported hook or custom registration).
- Access cost per function call (map lookup) vs pre-inlining.
- Must decide snapshot semantics (copy vs direct map).

### Option C: Native Primitive Closure
Register a Chariot function `belief` that performs a map lookup: `belief("env.temp")`.

Pros:
- Most natural syntax; shows up in runtime's own function list.
- No textual parsing; handled by the evaluator directly.

Cons:
- Requires modifying / extending Chariot (function registration or helper API).
- BeliefBase lifecycle and concurrency guarantees must be respected (snapshot vs live view).

### Option D: Move BeliefBase Into Chariot
Implement beliefs as a native Chariot tree or object and expose DSL functions (`belief-get`, `belief-set`).

Pros:
- Unified persistence/query (tree ops, serialization, remote sharing).
- Enables writing meta-reasoning and derived beliefs purely in DSL.

Cons:
- Higher coupling; harder to unit test agent logic without spinning a runtime.
- Performance overhead if every read/write passes through serialization layers.
- Migration complexity if belief schema evolves quickly.

### Option E: Hybrid (Primitive + Pre-Expansion Cache)
Keep Option A, but lazily compile and cache expanded expressions keyed by (rawExpr, beliefVersion). Fall back to a primitive for dynamic / unmatched cases.

### Choosing What to Use
| Scenario | Recommended |
|----------|-------------|
| Fast prototyping, minimal engine changes | A |
| Need iteration over beliefs or dynamic keys | B or C |
| Heavy DSL-driven reasoning, cross-agent persistence | D (after stabilizing schema) |
| Hot micro-conditions causing perf issues | E (A + cache) or C |

### Migration Path
Start with A → add a primitive (C) for new code while keeping A for backward-compatible plan strings → eventually retire A once all plans use the primitive.

### Performance Notes
Current A implementation executes a single regex pass. Typical guard expressions (tens of characters, < 5 belief references) have negligible added latency. If profiling later shows >5–10% agent tick time spent expanding, introduce a small LRU cache that stores expanded form per snapshot version (increment a monotonic belief version whenever a belief changes).

### Consistency Semantics
Each expansion uses a fresh snapshot; multi-step plans that evaluate the same guard multiple times within a tick may see updated values if beliefs changed between evaluations. If you require strict tick-level consistency, capture the snapshot once per tick and inject it (the agent loop already allows that extension).


## License

MIT – see `LICENSE`.
