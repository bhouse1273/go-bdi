package main

import (
	"context"
	"fmt"
	"time"

	"github.com/bhouse1273/go-bdi/internal/agent"
)

func main() {
	eng := mock.New()
	bb := agent.NewMemBeliefBase()
	a := agent.New(agent.AgentConfig{
		ID:           "agent.alpha",
		TickInterval: 200 * time.Millisecond,
	}, bb, eng)

	// Register console "hvac" actions
	a.RegisterAction("hvac_on", func(ctx *agent.ActContext) error {
		fmt.Println("[ACTION] hvac_on → publish command")
		return ctx.Publish("devices.hvac", map[string]any{"cmd": "hvac_on", "who": ctx.AgentID})
	})
	a.RegisterAction("hvac_off", func(ctx *agent.ActContext) error {
		fmt.Println("[ACTION] hvac_off → publish command")
		return ctx.Publish("devices.hvac", map[string]any{"cmd": "hvac_off", "who": ctx.AgentID})
	})

	// Demo plan: if hot, turn on hvac, wait until cool, then turn off
	coolRoom := &agent.Plan{
		Name:    "cool-room",
		Trigger: `bigger(belief("env.temp"), 25)`,
		Guard:   "true",
		Precond: "true",
		Steps: []agent.PlanStep{
			{Kind: agent.Act, Body: "hvac_on"},
			{Kind: agent.WaitFor, Body: `smaller(belief("env.temp"), 22)`, Timeout: 10 * time.Minute},
			{Kind: agent.Act, Body: "hvac_off"},
		},
		Postcond: "(true)",
		Priority: 10,
	}
	a.AddPlan(coolRoom)

	// Seed belief: temp=27
	a.Inbox() <- agent.Event{
		Kind: agent.Percept,
		Name: "temp_update",
		From: "sensor",
		At:   time.Now(),
		Data: map[string]any{"belief_key": "env.temp", "value": 27},
	}

	// Run the agent
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if err := a.Run(ctx); err != nil && err != context.Canceled {
			fmt.Println("agent error:", err)
		}
	}()

	// Let it tick a bit, then drop temperature to satisfy WaitFor
	time.Sleep(800 * time.Millisecond)
	a.Inbox() <- agent.Event{
		Kind: agent.Percept,
		Name: "temp_update",
		From: "sensor",
		At:   time.Now(),
		Data: map[string]any{"belief_key": "env.temp", "value": 21.3},
	}

	time.Sleep(800 * time.Millisecond)
	cancel()
	time.Sleep(200 * time.Millisecond)
	fmt.Println("done.")
}
