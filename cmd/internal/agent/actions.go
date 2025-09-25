package agent

import (
    "errors"
    "fmt"
    "time"

    "github.com/bhouse1273/go-chariot/configs"
    "github.com/bhouse1273/go-chariot/chariot"
)

type PrimitiveAction func(ctx *ActContext) error

type ActContext struct {
    AgentID  string
    Beliefs  BeliefBase
    PostEvent func(ev Event)
    Publish  func(topic string, msg any) error
    Bindings map[string]any
    Deadline time.Time
    Eval     chariot.Engine
}

type actionRegistry struct {
    m map[string]PrimitiveAction
}

func newActionRegistry() *actionRegistry {
    return &actionRegistry{m: map[string]PrimitiveAction{}}
}

func (r *actionRegistry) Register(name string, fn PrimitiveAction) {
    r.m[name] = fn
}

func (r *actionRegistry) Get(name string) (PrimitiveAction, bool) {
    fn, ok := r.m[name]
    return fn, ok
}
func (a *Agent) execAction(step PlanStep, it *Intention, now time.Time) error {
    b := step.Body
    // if looks like a Chariot expression, just EvalAny (no-op in mock)
    
    if len(b) > 0 && (b[0] == '(' orEq(b, "true") orEq(b, "false")) {
        _, err := a.chariot.EvalAny(b, a.viewWith(it))
        return err
    }
    fn, ok := a.actions.Get(b)
    if !ok {
        return fmt.Errorf("unknown action %q", b)
    }
    ctx := &ActContext{
        AgentID: a.cfg.ID,
        Beliefs: a.bb,
        PostEvent: func(ev Event){ a.inbox <- ev },
        Publish: a.Publish,
        Bindings: it.top().Bindings,
        Deadline: now.Add(step.Timeout),
        Eval: a.chariot,
    }
    return fn(ctx)
}

func orEq(s, lit string) bool { return s == lit }
