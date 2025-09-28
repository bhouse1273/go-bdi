package agent

import "time"

type EventKind int

const (
    Percept EventKind = iota
    Message
    Internal
)

type Event struct {
    Kind EventKind
    Name string
    Data map[string]any
    At   time.Time
    From string
}
