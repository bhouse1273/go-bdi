package agent

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	chariot "github.com/bhouse1273/chariot-ecosystem/services/go-chariot/chariot"
	cfg "github.com/bhouse1273/chariot-ecosystem/services/go-chariot/configs"
	"github.com/bhouse1273/chariot-ecosystem/services/go-chariot/logs"
	"github.com/bhouse1273/chariot-ecosystem/services/go-chariot/vault"
)

// InitChariotSession sets up the pieces of Chariot that are required even when
// we are not launching the full REST service. It returns an adapter Runtime
// suitable for the BDI Agent along with the underlying session (for optional
// advanced use) and a cleanup function.
//
// Steps:
//  1. Ensure a logger is installed.
//  2. Initialize Vault client (key / secret retrieval for backends).
//  3. Create a SessionManager (timeout + cleanup interval from config; fallbacks provided).
//  4. Create a single long-lived Session for this process / agent.
//  5. Extract the *chariot.Runtime from the session via reflective probes (to avoid
//     tight coupling with session internals) and adapt it.
//
// The caller may override timeout / cleanup by setting CHARIOT_TIMEOUT (minutes) in env
// before invocation (as the configs package will have bound it if main mirrored the
// service's flag/env initialization). If not, defaults are used.
func InitChariotSession(userID, token string) (Runtime, any, func(), error) {
	// 1. Logger
	if cfg.ChariotLogger == nil { // install default if not already set by caller
		l := logs.NewZapLogger()
		cfg.ChariotLogger = l
	}
	// 2. Vault (best effort)
	if err := vault.InitVaultClient(); err != nil {
		// We do not fail hard—surface the error so caller can decide.
		return nil, nil, nil, fmt.Errorf("vault initialization failed: %w", err)
	}
	// 3. SessionManager
	timeoutMin := cfg.ChariotConfig.Timeout
	if timeoutMin <= 0 {
		timeoutMin = 30
	}
	cleanInterval := 5 * time.Minute
	sm := chariot.NewSessionManager(time.Duration(timeoutMin)*time.Minute, cleanInterval)
	// 4. Session
	if userID == "" {
		userID = "system"
	}
	if token == "" {
		token = "bdi-session"
	}
	sess := sm.NewSession(userID, cfg.ChariotLogger, token)
	// Optionally set OnStart/OnExit if provided in config
	if cfg.ChariotConfig.OnStart != "" {
		sess.SetOnStart(cfg.ChariotConfig.OnStart)
	}
	if cfg.ChariotConfig.OnExit != "" {
		sess.SetOnExit(cfg.ChariotConfig.OnExit)
	}

	// 5. Extract runtime from session
	rt, err := extractRuntimeFromSession(sess)
	if err != nil {
		return nil, nil, nil, err
	}
	// Start session loop only if there is a reason (OnStart/OnExit script or headless flag).
	// In the BDI embedding case we usually just need the runtime; spawning an extra
	// goroutine without hooks adds noise. Headless implies user expects lifecycle hooks.
	if cfg.ChariotConfig.Headless || sess.OnStart != "" || sess.OnExit != "" {
		sess.Run() // session.Run itself spawns its internal goroutine
	}

	cleanup := func() {
		// currently nothing explicit beyond allowing session GC; placeholder for future.
	}
	return WrapChariotRuntime(rt), sess, cleanup, nil
}

// extractRuntimeFromSession attempts to locate a *chariot.Runtime within a session
// using a small sequence of reflective strategies so we do not depend on a specific
// exported accessor name. This keeps go-bdi loosely coupled to Chariot internals.
func extractRuntimeFromSession(sess any) (*chariot.Runtime, error) {
	// Strategy 1: method Runtime() *chariot.Runtime
	if r, ok := callRuntimeMethod(sess, "Runtime"); ok {
		return r, nil
	}
	// Strategy 2: method GetRuntime() *chariot.Runtime
	if r, ok := callRuntimeMethod(sess, "GetRuntime"); ok {
		return r, nil
	}
	// Strategy 3: exported field named Runtime / Rt / R / Engine
	if r, ok := findRuntimeField(sess); ok {
		return r, nil
	}
	return nil, errors.New("could not extract *chariot.Runtime from session; update bootstrap logic")
}

func callRuntimeMethod(sess any, name string) (*chariot.Runtime, bool) {
	v := reflect.ValueOf(sess)
	if !v.IsValid() {
		return nil, false
	}
	m := v.MethodByName(name)
	if !m.IsValid() {
		return nil, false
	}
	if m.Type().NumIn() != 0 || m.Type().NumOut() == 0 {
		return nil, false
	}
	out := m.Call(nil)
	if len(out) == 0 {
		return nil, false
	}
	if rt, ok := out[0].Interface().(*chariot.Runtime); ok {
		return rt, true
	}
	return nil, false
}

func findRuntimeField(sess any) (*chariot.Runtime, bool) {
	v := reflect.ValueOf(sess)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, false
	}
	candidates := []string{"Runtime", "Rt", "R", "Engine"}
	for _, name := range candidates {
		f := v.FieldByName(name)
		if !f.IsValid() {
			continue
		}
		if f.Kind() == reflect.Pointer && f.Type().String() == "*chariot.Runtime" {
			if rt, ok := f.Interface().(*chariot.Runtime); ok {
				return rt, true
			}
		}
	}
	// Fallback: scan all fields for *chariot.Runtime type
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && f.Type().String() == "*chariot.Runtime" {
			if rt, ok := f.Interface().(*chariot.Runtime); ok {
				return rt, true
			}
		}
	}
	return nil, false
}
