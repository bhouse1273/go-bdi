package agent

import "time"

type CommitmentStrategy int
const (
    Blind CommitmentStrategy = iota
    SingleMinded
    OpenMinded
)

type PlanInstance struct {
    Plan     *Plan
    Cursor   int
    Bindings map[string]any
    Started  time.Time
}

type Intention struct {
    ID        string
    Desire    Desire
    Stack     []*PlanInstance
    Priority  int
    Strategy  CommitmentStrategy
    LastTick  time.Time
}

func (it *Intention) top() *PlanInstance {
    if len(it.Stack) == 0 { return nil }
    return it.Stack[len(it.Stack)-1]
}
