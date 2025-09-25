package main

import (
	"context"
	"fmt"
	"time"

	cfg "github.com/bhouse1273/chariot-ecosystem/services/go-chariot/configs"
	"github.com/bhouse1273/go-bdi/cmd/internal/agent"
	"github.com/bhouse1273/kissflag"
)

func init() {
	kissflag.SetPrefix("CHARIOT_")

	// Read configuration from environment variables
	cfg.ChariotConfig.BoolVar("headless", &cfg.ChariotConfig.Headless, false)
	cfg.ChariotConfig.IntVar("port", &cfg.ChariotConfig.Port, 8087)
	cfg.ChariotConfig.IntVar("timeout", &cfg.ChariotConfig.Timeout, 30)
	cfg.ChariotConfig.BoolVar("verbose", &cfg.ChariotConfig.Verbose, false)
	cfg.ChariotConfig.BoolVar("ssl", &cfg.ChariotConfig.SSL, false)
	// Couchbase connectivity
	cfg.ChariotConfig.StringVar("couchbase_url", &cfg.ChariotConfig.CBUrl, "localhost")
	cfg.ChariotConfig.StringVar("couchbase_user", &cfg.ChariotConfig.CBUser, "")
	cfg.ChariotConfig.StringVar("couchbase_password", &cfg.ChariotConfig.CBPassword, "")
	cfg.ChariotConfig.StringVar("couchbase_bucket", &cfg.ChariotConfig.CBBucket, "chariot")
	cfg.ChariotConfig.StringVar("couchbase_scope", &cfg.ChariotConfig.CBScope, "_default")
	// MySQL specific configuration
	cfg.ChariotConfig.StringVar("sql_driver", &cfg.ChariotConfig.SQLDriver, "mysql")
	cfg.ChariotConfig.StringVar("sql_host", &cfg.ChariotConfig.SQLHost, "")
	cfg.ChariotConfig.StringVar("sql_user", &cfg.ChariotConfig.SQLUser, "")
	cfg.ChariotConfig.StringVar("sql_password", &cfg.ChariotConfig.SQLPassword, "")
	cfg.ChariotConfig.StringVar("sql_database", &cfg.ChariotConfig.SQLDatabase, "")
	cfg.ChariotConfig.IntVar("sql_port", &cfg.ChariotConfig.SQLPort, 3306)
	// Vault configuration
	cfg.ChariotConfig.StringVar("vault_name", &cfg.ChariotConfig.VaultName, "chariot-vault")
	cfg.ChariotConfig.StringVar("vault_key_prefix", &cfg.ChariotConfig.VaultKeyPrefix, "jpkey")
	// File serialization path
	cfg.ChariotConfig.StringVar("data_path", &cfg.ChariotConfig.DataPath, "./data")
	// Tree serialization path
	cfg.ChariotConfig.StringVar("tree_path", &cfg.ChariotConfig.TreePath, "./data/trees")
	// Tree serialization format
	cfg.ChariotConfig.StringVar("tree_format", &cfg.ChariotConfig.TreeFormat, "gob")
	// Cert path
	cfg.ChariotConfig.StringVar("cert_path", &cfg.ChariotConfig.CertPath, "../.certs")
	// Function library
	cfg.ChariotConfig.StringVar("function_lib", &cfg.ChariotConfig.FunctionLib, "stlib.json")
	// Bootstrap script
	cfg.ChariotConfig.StringVar("bootstrap", &cfg.ChariotConfig.Bootstrap, "bootstrap.ch")

	// Bind evars
	kissflag.BindAllEVars(cfg.ChariotConfig)

}

func main() {
	// Initialize minimal Chariot session environment (config + vault + session + runtime)
	baseRT, _, cleanup, err := agent.InitChariotSession("agent.alpha", "")
	if err != nil {
		fmt.Println("failed to init chariot session:", err)
		return
	}
	defer cleanup()

	bb := agent.NewMemBeliefBase()
	// Option A: wrap runtime so expressions can inline belief("key")
	rt := agent.WrapWithBeliefExpansion(baseRT, bb)
	a := agent.New(agent.AgentConfig{
		ID:           "agent.alpha",
		TickInterval: 200 * time.Millisecond,
	}, bb, rt)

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

	// (Optional) Demonstrate access to config (ensures package referenced so init runs)
	_ = cfg.ChariotConfig.Timeout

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
