package agent

import (
    "context"
    "errors"
    "fmt"
    "sort"
    "time"

    "bdi-starter/internal/chariot"
    "bdi-starter/internal/util"
)

type AgentConfig struct {
    ID           string
    TickInterval time.Duration
}

type Agent struct {
    cfg         AgentConfig
    bb          BeliefBase
    chariot     chariot.Engine
    inbox       chan Event
    plans       []*Plan
    actions     *actionRegistry
    intentions  []*Intention

    // app-provided publisher (wire to NSQ or anything); demo prints to stdout
    Publish func(topic string, msg any) error

    // internal
    staged []Desire
}

func New(cfg AgentConfig, bb BeliefBase, eng chariot.Engine) *Agent {
    return &Agent{
        cfg: cfg,
        bb: bb,
        chariot: eng,
        inbox: make(chan Event, 1024),
        actions: newActionRegistry(),
        Publish: func(topic string, msg any) error {
            fmt.Printf("[PUBLISH] topic=%s msg=%v\n", topic, msg)
            return nil
        },
    }
}

func (a *Agent) AddPlan(p *Plan) { a.plans = append(a.plans, p) }
func (a *Agent) RegisterAction(name string, fn PrimitiveAction) { a.actions.Register(name, fn) }
func (a *Agent) Inbox() chan<- Event { return a.inbox }

func (a *Agent) Run(ctx context.Context) error {
    if a.bb == nil || a.chariot == nil { return errors.New("agent missing bb or chariot") }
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
            a.generateOptions(now)
            a.filterAndCommit(now)
            a.stepIntentions(now)
            a.reviseIntentions(now)
        }
    }
}

func (a *Agent) handleEvent(ev Event) {
    switch ev.Kind {
    case Percept:
        if key, ok := ev.Data["belief_key"].(string); ok {
            a.bb.Upsert(Belief{
                Key: key,
                Value: BeliefValue{Type: "json", Raw: []byte(fmt.Sprintf("%v", ev.Data["value"]))},
                Source: ev.From, At: ev.At,
            })
        }
    case Message:
        // adapt as needed
    }
}

func (a *Agent) view() map[string]any {
    return map[string]any{
        "bb": a.bb.Snapshot(),
        "now": time.Now(),
    }
}

func (a *Agent) viewWith(it *Intention) map[string]any {
    v := a.view()
    v["desire"] = it.Desire
    v["bindings"] = it.top().Bindings
    return v
}

func (a *Agent) stageDesire(d Desire) { a.staged = append(a.staged, d) }
func (a *Agent) collectStagedDesires() []Desire {
    ds := a.staged
    a.staged = nil
    return ds
}

func (a *Agent) generateOptions(now time.Time) {
    // Demo rule: if (> (belief "env.temp") 25) then desire cool room
    hot, _ := a.chariot.EvalBool(`> (belief "env.temp") 25`, a.view())
    if hot {
        d := Desire{
            ID: util.NewID("desire"),
            Type: Achieve,
            Phi: `< (belief "env.temp") 22`,
            Context: `> (belief "env.temp") 25`,
            Utility: 1.0,
            Source: "self",
            CreatedAt: now,
        }
        a.stageDesire(d)
    }
}

func (a *Agent) selectPlanForDesire(d Desire) *Plan {
    for _, p := range a.plans {
        trigOk, _ := a.chariot.EvalBool(p.Trigger, a.view())
        guardOk, _ := a.chariot.EvalBool(p.Guard, a.view())
        if trigOk && guardOk {
            return p
        }
    }
    return nil
}

func (a *Agent) filterAndCommit(now time.Time) {
    candidates := a.collectStagedDesires()
    sort.Slice(candidates, func(i, j int) bool { return candidates[i].Utility > candidates[j].Utility })
    for _, d := range candidates {
        // Skip if already satisfied
        sat, _ := a.chariot.EvalBool(d.Phi, a.view())
        if d.Type == Achieve && sat { continue }
        if pl := a.selectPlanForDesire(d); pl != nil {
            it := &Intention{
                ID: util.NewID("int"),
                Desire: d,
                Stack: []*PlanInstance{{Plan: pl, Cursor: 0, Bindings: map[string]any{}}},
                Priority: pl.Priority,
                Strategy: SingleMinded,
            }
            a.intentions = append(a.intentions, it)
        }
    }
}

func (a *Agent) stepIntentions(now time.Time) {
    for _, it := range a.intentions {
        frame := it.top()
        if frame == nil { continue }
        if frame.Cursor >= len(frame.Plan.Steps) {
            // check postcond (best-effort)
            it.Stack = it.Stack[:len(it.Stack)-1]
            continue
        }
        step := frame.Plan.Steps[frame.Cursor]
        switch step.Kind {
        case Act:
            if err := a.execAction(step, it, now); err == nil {
                frame.Cursor++
            }
        case SubGoal:
            // left as an exercise
            frame.Cursor++
        case WaitFor:
            ready, _ := a.chariot.EvalBool(step.Body, a.viewWith(it))
            if ready { frame.Cursor++ }
        }
        it.LastTick = now
    }
    // drop finished
    kept := a.intentions[:0]
    for _, it := range a.intentions {
        if it.top() != nil {
            kept = append(kept, it)
        }
    }
    a.intentions = kept
}

func (a *Agent) reviseIntentions(now time.Time) {
    // Simple single-minded: drop if current step's DropCond holds
    kept := a.intentions[:0]
    for _, it := range a.intentions {
        frame := it.top()
        if frame == nil { continue }
        step := frame.Plan.Steps[frame.Cursor]
        if step.DropCond != "" {
            drop, _ := a.chariot.EvalBool(step.DropCond, a.viewWith(it))
            if drop { continue }
        }
        kept = append(kept, it)
    }
    a.intentions = kept
}

// Helpers to construct beliefs
func NewNumBelief(key string, value float64, at time.Time) Belief {
    return Belief{
        Key: key,
        Value: BeliefValue{Type: "number", Raw: []byte(fmt.Sprintf("%g", value))},
        Source: "self", At: at,
    }
}
