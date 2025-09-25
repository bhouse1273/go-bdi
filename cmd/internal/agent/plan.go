package agent

import "time"

type StepKind int

const (
    Act StepKind = iota
    SubGoal
    WaitFor
)

type PlanStep struct {
    Kind       StepKind
    Body       string
    Timeout    time.Duration
    CommitCond string
    DropCond   string
}

type Plan struct {
    Name     string
    Trigger  string
    Guard    string
    Precond  string
    Steps    []PlanStep
    Postcond string
    Priority int
}

type GoalType string
const (
    Achieve GoalType = "achieve"
    Maintain GoalType = "maintain"
)

type Desire struct {
    ID        string
    Type      GoalType
    Phi       string // goal condition
    Context   string
    Utility   float64
    Deadline  *time.Time
    Params    map[string]any
    Source    string
    CreatedAt time.Time
}
