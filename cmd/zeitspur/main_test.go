package main

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/smeir/zeitspur/internal/activity"
	"github.com/smeir/zeitspur/internal/config"
)

func TestCopilotMessageBuilderUsesDollarDisplayUnit(t *testing.T) {
	cfg := config.Config{
		App:     config.AppConfig{Language: "en"},
		Copilot: config.CopilotConfig{DisplayUnit: config.CopilotDisplayUnitDollars},
	}

	_, body := copilotMessageBuilder(cfg)(2500, 2500)
	want := "$25.00 of $25.00 US dollars consumed today."
	if body != want {
		t.Fatalf("notification body = %q, want %q", body, want)
	}
}

// TestAutoProviderSurvivesRepeatedFailure polls twice without a D-Bus. The
// failed first attempt must not leave a nil provider behind.
func TestAutoProviderSurvivesRepeatedFailure(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/bus")
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path=/nonexistent/bus")
	for _, mode := range []string{config.ActivityModeIdleAndLock, config.ActivityModeLockOnly} {
		t.Run(mode, func(t *testing.T) {
			p := &autoProvider{activityMode: mode}
			for range 2 {
				state, err := p.CurrentState(context.Background())
				if err == nil || state != activity.ActivityUnknown {
					t.Fatalf("state = %v, err = %v, want unknown and an error", state, err)
				}
			}
			if err := p.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
		})
	}
}

func TestEnsureSingleInstance(t *testing.T) {
	dbPath := t.TempDir() + "/test.db"
	// A leftover PID file that names a running process must not block a start.
	if err := os.WriteFile(dbPath+".pid", []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatalf("write stale pid file: %v", err)
	}
	release, err := ensureSingleInstance(dbPath)
	if err != nil {
		t.Fatalf("first instance: %v", err)
	}
	if _, err := ensureSingleInstance(dbPath); err == nil {
		t.Fatal("second instance was allowed")
	}
	release()
	release, err = ensureSingleInstance(dbPath)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	release()
}
