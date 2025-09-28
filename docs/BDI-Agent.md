Awesome—let’s design a lean BDI kernel in Go that plays nicely with NSQ/JSON for comms and uses your Chariot language for high-level semantics (guards, utility, action bodies). Below is a concrete architecture + code skeleton you can drop into a repo and iterate.

---

# High-level shape

**Event loop (single ownership of agent state):**

1. **Perceive** → update BeliefBase from inbound messages/sensors.
2. **Option generation** → turn external/internal events into candidate **Desires**.
3. **Filter & select** → pick Desires (via Chariot guards/utility) → (re)form **Intentions**.
4. **Execute** one step from each active **Intention** (round-robin or priority).
5. **Monitor** commitment conditions; revise intentions; repeat.

Everything that mutates beliefs/intentions happens on the agent goroutine; IO (NSQ) is handled by workers pushing events into the agent’s inbox channel.

---

# Core data model

## Beliefs

* **Facts** (key/value/typed), **derived beliefs** (computed via Chariot), optional **confidence** and **expiry**.
* Truth maintenance (lightweight): keep **justifications** for inferred beliefs; retract when antecedents vanish.

```go
type BeliefValue struct {
    Type   string          `json:"type"`   // "string","number","bool","json"
    Raw    json.RawMessage `json:"raw"`
}

type Belief struct {
    Key        string       `json:"key"`
    Value      BeliefValue  `json:"value"`
    Confidence float64      `json:"confidence"` // 0..1
    Source     string       `json:"source"`     // "sensor/nsq/self"
    At         time.Time    `json:"at"`
    TTL        time.Duration `json:"ttl"`       // 0 = persistent
    // For truth maintenance (optional)
    Justifies  []string     `json:"justifies"`  // keys this belief supports
    SupportedBy []string    `json:"supported_by"`
}

type BeliefQuery struct {
    KeyPrefix string
    Where     string // Chariot predicate, e.g., `= (and (> (value temp) 25) (= (source) "sensor"))`
}

type BeliefBase interface {
    Upsert(b Belief)
    Get(key string) (Belief, bool)
    Delete(key string)
    Query(q BeliefQuery) []Belief
    SweepExpired(now time.Time)
}
```

An in-memory map + indices is fine to start; persist snapshots (e.g., BoltDB/Badger) if you want recovery.

## Desires (Goals)

Two classic types:

* **Achievement**: make φ true once (`deliver(pkg123)`).
* **Maintenance**: keep φ true as long as context holds (`keep(temp between 20..22)`).

Attributes: priority, deadline, utility (computed), context/activation guards, commitment strategy.

```go
type GoalType string
const (
    Achieve GoalType = "achieve"
    Maintain GoalType = "maintain"
)

type Desire struct {
    ID         string
    Type       GoalType
    Phi        string // Chariot condition representing the goal state
    Context    string // Chariot predicate: when the desire is relevant
    Utility    float64
    Deadline   *time.Time
    Params     map[string]any
    Source     string // "external","self","norm"
    CreatedAt  time.Time
}
```

## Intentions

An **Intention** is a commitment to a **PlanInstance** (stack) that should achieve/maintain a desire.

```go
type StepKind int
const (
    Act StepKind = iota
    SubGoal
    WaitFor
)

type PlanStep struct {
    Kind        StepKind
    Body        string         // Chariot expression or primitive action key
    Timeout     time.Duration  // for WaitFor/Act
    CommitCond  string         // Chariot predicate to stay committed
    DropCond    string         // Chariot predicate to drop
}

type Plan struct {
    Name        string
    Trigger     string   // Chariot predicate over event/beliefs
    Guard       string   // Chariot predicate over beliefs & params
    Precond     string   // must hold before executing
    Steps       []PlanStep
    Postcond    string   // expected to hold after
    Priority    int
}

type PlanInstance struct {
    Plan     *Plan
    Cursor   int
    Bindings map[string]any // parameter bindings
    Started  time.Time
}

type CommitmentStrategy int
const (
    Blind CommitmentStrategy = iota        // never reconsider until success/failure
    SingleMinded                           // reconsider if plan becomes impossible
    OpenMinded                             // reconsider if better option appears
)

type Intention struct {
    ID          string
    Desire      Desire
    Stack       []*PlanInstance // allow subgoals to push frames
    Priority    int
    Strategy    CommitmentStrategy
    LastTick    time.Time
}
```

---

# Internal event model

```go
type EventKind int
const (
    Percept EventKind = iota
    Message
    Internal
)

type Event struct {
    Kind   EventKind
    Name   string            // e.g., "temp_update","goal_request"
    Data   map[string]any    // JSON payload
    At     time.Time
    From   string
}
```

The **inbox** is a buffered `chan Event`. NSQ consumers and sensors push here.

---

# The Agent

```go
type AgentConfig struct {
    ID             string
    NSQLookupd     []string
    Topics         []string // inbound topics to subscribe
    PublishTopic   string
    MaxParallelActs int     // safeguard; actions still scheduled from single loop
    TickInterval   time.Duration
}

type Chariot interface {
    EvalBool(expr string, ctx map[string]any) (bool, error)
    EvalNum(expr string, ctx map[string]any) (float64, error)
    EvalAny(expr string, ctx map[string]any) (any, error)
}

type PrimitiveAction func(ctx *ActContext) error

type ActContext struct {
    AgentID   string
    Beliefs   BeliefBase
    PostEvent func(ev Event)
    Publish   func(topic string, msg any) error
    Bindings  map[string]any
    Deadline  time.Time
    // Optionally expose Chariot if primitives want to use it
    Eval      Chariot
}

type Agent struct {
    cfg       AgentConfig
    bb        BeliefBase
    chariot   Chariot
    inbox     chan Event
    plans     []*Plan
    actions   map[string]PrimitiveAction
    intentions []*Intention

    // NSQ producers/consumers live outside and push into inbox/publish via funcs
}
```

---

# Scheduling loop (sense–option–filter–act–revise)

```go
func (a *Agent) Run(ctx context.Context) error {
    ticker := time.NewTicker(a.cfg.TickInterval)
    defer ticker.Stop()

    for {
        select {
        case <-ctx.Done():
            return ctx.Err()

        case ev := <-a.inbox:
            a.handleEvent(ev)

        case <-ticker.C:
            now := time.Now()
            a.bb.SweepExpired(now)
            a.generateOptions(now) // desires from events/beliefs
            a.filterAndCommit(now) // choose desires → intentions
            a.stepIntentions(now)  // execute one step per intention
            a.reviseIntentions(now)
        }
    }
}
```

### 1) Perception → beliefs

* Normalize external JSON into `Belief` updates.
* For messages, both **event** and **belief** updates can occur.

```go
func (a *Agent) handleEvent(ev Event) {
    switch ev.Kind {
    case Percept:
        // Example: upsert temp reading
        if key, ok := ev.Data["belief_key"].(string); ok {
            a.bb.Upsert(Belief{
                Key: key, Value: toBeliefValue(ev.Data["value"]),
                Source: ev.From, At: ev.At,
            })
        }
    case Message:
        // Optionally push goal requests as desires
        if ev.Name == "goal_request" {
            // store in a staging queue or directly as pending desire
            // (kept simple: embed as event; option generation will see it)
        }
    }
}
```

### 2) Option generation

* Convert recent events + current context into **candidate desires**.
* Your **Chariot** evaluator runs the relevance predicates.

```go
func (a *Agent) generateOptions(now time.Time) {
    // Example: if temp > 25, create desire to "achieve (room_cooled)"
    hot, _ := a.chariot.EvalBool(`> (belief "env.temp") 25`, a.view())
    if hot {
        d := Desire{
            ID: uuid(), Type: Achieve,
            Phi: `(= (belief "env.state") "cooled")`,
            Context: `(> (belief "env.temp") 25)`,
            Utility: 0, Source: "self", CreatedAt: now,
        }
        d.Utility, _ = a.chariot.EvalNum(`utility-cool-room`, map[string]any{
            "now": now, "bb": a.view(),
        })
        a.stageDesire(d)
    }
}
```

### 3) Filter & select

* Remove dominated/conflicting desires; respect deadlines; compute utility.
* Choose set to commit (e.g., top-k by utility subject to resource limits).

```go
func (a *Agent) filterAndCommit(now time.Time) {
    candidates := a.collectStagedDesires()
    sort.Slice(candidates, func(i,j int) bool { return candidates[i].Utility > candidates[j].Utility })

    for _, d := range candidates {
        // Skip if already satisfied (achievement) or already maintained (maintenance)
        satisfied, _ := a.chariot.EvalBool(d.Phi, a.view())
        if d.Type == Achieve && satisfied { continue }

        // Find a plan whose Trigger/Guard fire
        if pl := a.selectPlanForDesire(d); pl != nil {
            a.intentions = append(a.intentions, &Intention{
                ID: uuid(), Desire: d, Stack: []*PlanInstance{{Plan: pl, Cursor:0, Bindings: map[string]any{}}},
                Priority: pl.Priority, Strategy: SingleMinded,
            })
        }
    }
}
```

### 4) Execute one step per intention

* Primitive actions call out to NSQ or internal effects.
* Subgoals push new `PlanInstance` frames.
* WaitFor evaluates a Chariot condition until true or timeout.

```go
func (a *Agent) stepIntentions(now time.Time) {
    // simple round-robin
    for _, it := range a.intentions {
        if len(it.Stack) == 0 { continue }
        frame := it.Stack[len(it.Stack)-1]
        if frame.Cursor >= len(frame.Plan.Steps) {
            // plan finished → success; check postcondition, maybe pop
            ok, _ := a.chariot.EvalBool(frame.Plan.Postcond, a.view())
            it.Stack = it.Stack[:len(it.Stack)-1]
            if len(it.Stack) == 0 && ok {
                // Intention satisfied; drop intention
            }
            continue
        }

        step := frame.Plan.Steps[frame.Cursor]
        switch step.Kind {
        case Act:
            if err := a.execAction(step, it, now); err == nil {
                frame.Cursor++
            } else {
                // mark failure; maybe replan or drop
            }
        case SubGoal:
            // create subgoal desire → choose subplan now (depth-first)
            sub := a.instantiateSubPlan(step, it)
            if sub != nil {
                it.Stack = append(it.Stack, sub)
            } else {
                // cannot achieve; handle per strategy
            }
        case WaitFor:
            ready, _ := a.chariot.EvalBool(step.Body, a.viewWith(it))
            if ready { frame.Cursor++ }
        }
    }
}
```

### 5) Intention revision

* Enforce commitment strategy (single-minded/open-minded), drop on `DropCond`, etc.

```go
func (a *Agent) reviseIntentions(now time.Time) {
    kept := a.intentions[:0]
    for _, it := range a.intentions {
        if len(it.Stack) == 0 { continue } // finished
        frame := it.Stack[len(it.Stack)-1]
        // drop if commit condition fails
        if frame.Plan.Steps[frame.Cursor].CommitCond != "" {
            ok, _ := a.chariot.EvalBool(frame.Plan.Steps[frame.Cursor].CommitCond, a.viewWith(it))
            if !ok { continue }
        }
        kept = append(kept, it)
    }
    a.intentions = kept
}
```

---

# Plan library & primitives

You can keep plans in JSON/TOML and load at startup, or define them in code. Guards/conditions/bodies are Chariot strings; primitive actions are Go functions keyed by a name.

```go
func (a *Agent) RegisterAction(name string, fn PrimitiveAction) {
    if a.actions == nil { a.actions = map[string]PrimitiveAction{} }
    a.actions[name] = fn
}

func (a *Agent) execAction(step PlanStep, it *Intention, now time.Time) error {
    // If Body starts with '(' treat as Chariot form; else primitive key
    b := strings.TrimSpace(step.Body)
    if strings.HasPrefix(b, "(") || strings.HasPrefix(b, "=") {
        _, err := a.chariot.EvalAny(b, a.viewWith(it))
        return err
    }
    act, ok := a.actions[b]
    if !ok { return fmt.Errorf("unknown action %q", b) }
    ctx := &ActContext{
        AgentID: a.cfg.ID,
        Beliefs: a.bb,
        Publish: a.publishNSQ,
        PostEvent: func(ev Event){ a.inbox <- ev },
        Bindings: it.Stack[len(it.Stack)-1].Bindings,
        Deadline: now.Add(step.Timeout),
        Eval:     a.chariot,
    }
    return act(ctx)
}
```

**Example plan (in code):**

```go
coolRoom := &Plan{
    Name: "cool-room",
    Trigger: `(> (belief "env.temp") 25)`,
    Guard:   `(device-available "hvac")`,
    Precond: `(true)`,
    Steps: []PlanStep{
        {Kind: Act, Body: "hvac_on"},
        {Kind: WaitFor, Body: `(< (belief "env.temp") 22)`, Timeout: 10*time.Minute},
        {Kind: Act, Body: "hvac_off"},
    },
    Postcond: `(= (belief "env.state") "cooled")`,
    Priority: 10,
}
```

**Primitive examples:**

```go
agent.RegisterAction("hvac_on", func(ctx *ActContext) error {
    // publish a command via NSQ
    cmd := map[string]any{"cmd":"hvac_on", "who":ctx.AgentID}
    return ctx.Publish("devices.hvac", cmd)
})
agent.RegisterAction("hvac_off", func(ctx *ActContext) error {
    return ctx.Publish("devices.hvac", map[string]any{"cmd":"hvac_off"})
})
```

---

# NSQ wiring (sketch)

* **Inbound**: subscribe to `agents.<id>.in` and any domain topics; push messages to `inbox`.
* **Outbound**: provide `publishNSQ(topic, payload)` used by actions.

```go
func (a *Agent) publishNSQ(topic string, payload any) error {
    b, _ := json.Marshal(payload)
    return a.nsqProducer.Publish(topic, b)
}

func (a *Agent) nsqHandler(m *nsq.Message) error {
    var msg map[string]any
    if err := json.Unmarshal(m.Body, &msg); err != nil { return err }
    ev := Event{Kind: Message, Name: asString(msg["type"]), Data: msg, At: time.Now(), From: "nsq"}
    a.inbox <- ev
    return nil
}
```

---

# Chariot integration points

Use Chariot for:

* **Guards/conditions** (`Guard`, `Precond`, `CommitCond`, `DropCond`, `WaitFor`, `Postcond`).
* **Utility** functions (score options).
* **High-level actions** (when you don’t want a primitive).

Provide a **view** for evaluator:

```go
func (a *Agent) view() map[string]any {
    // expose a read-only projection for Chariot
    return map[string]any{
        "belief": func(key string) any {
            if b, ok := a.bb.Get(key); ok { return json.RawMessage(b.Value.Raw) }
            return nil
        },
        "now": time.Now(),
    }
}
func (a *Agent) viewWith(it *Intention) map[string]any {
    v := a.view()
    v["desire"] = it.Desire
    v["bindings"] = it.Stack[len(it.Stack)-1].Bindings
    return v
}
```

---

# Commitment & conflict policies

* **Resource conflicts**: annotate plans with resource tags (e.g., `"hvac"`) and allow only one intention using a resource at a time. Pre-check before committing; or use a simple resource lock map.
* **Commitment strategies** (toggle per intention):

  * *Blind*: ignore better options; finish.
  * *Single-minded*: drop if plan impossible (`Guard` or `CommitCond` fails).
  * *Open-minded*: periodically re-evaluate utility; preempt if Δutility exceeds threshold.

---

# Belief revision & uncertainty (optional but useful)

* Add **version** and **confidence**; merge rule: newest wins, or highest confidence if timestamps close.
* For derived beliefs, keep **justification edges**: when a base belief is deleted/expired, retract dependents.

---

# Testing strategy

* Run the agent loop with a fake clock and a **stub Chariot** evaluator that returns deterministic booleans/numbers.
* Inject events through `inbox` and assert on resulting belief/intention states (no NSQ needed for unit tests).
* For integration, spin up nsqd locally, publish JSON fixtures, assert primitive actions publish expected commands.

---

# Minimal wire-up (main)

```go
func main() {
    cfg := AgentConfig{
        ID: "agent.alpha",
        NSQLookupd: []string{"127.0.0.1:4161"},
        Topics: []string{"agents.agent.alpha.in", "devices.events"},
        PublishTopic: "agents.out",
        TickInterval: 200 * time.Millisecond,
        MaxParallelActs: 4,
    }

    agent := &Agent{
        cfg: cfg,
        bb:  NewMemBeliefBase(),
        chariot: NewChariotVM(), // your evaluator
        inbox: make(chan Event, 1024),
        plans: []*Plan{ coolRoom /*, ... */ },
    }

    // register primitives
    agent.RegisterAction("hvac_on", hvacOnPrimitive)
    agent.RegisterAction("hvac_off", hvacOffPrimitive)

    // start nsq consumers/producers (not shown) and run
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    if err := agent.Run(ctx); err != nil { log.Fatal(err) }
}
```

---

# Why this structure works for your stack

* **Go-centric concurrency**: single stateful event loop avoids locks for beliefs/intentions; IO is offloaded to goroutines feeding the inbox.
* **NSQ/JSON**: natural fit for Message events and primitive actions publishing domain commands.
* **Chariot for semantics**: you keep all high-level reasoning (guards/utility/conditions) in your DSL and only keep scheduling/plumbing in Go.
* **Replaceable pieces**: you can swap the BeliefBase (in-mem → BoltDB), the scheduler (RR → priority/EDF), and add norms/roles later without touching comms.

---

If you want, I can turn this into a tiny starter repo (module layout, in-memory BeliefBase, mock Chariot that parses a minimal subset, and an NSQ-free test harness) so you can start plugging in real Chariot and your domain primitives.
