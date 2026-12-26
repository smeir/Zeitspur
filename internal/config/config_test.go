package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad_EmptyPathReturnsDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("load empty path: %v", err)
	}
	if cfg.PollInterval() != DefaultPollInterval {
		t.Fatalf("expected default poll interval %v, got %v", DefaultPollInterval, cfg.PollInterval())
	}
	if cfg.IdleThreshold() != DefaultIdleThreshold {
		t.Fatalf("expected default idle threshold %v, got %v", DefaultIdleThreshold, cfg.IdleThreshold())
	}
	if cfg.ActivityMode() != DefaultActivityMode {
		t.Fatalf("expected default activity mode %q, got %q", DefaultActivityMode, cfg.ActivityMode())
	}
	if cfg.Server.ListenAddress != DefaultListenAddress {
		t.Fatalf("expected default listen address %q, got %q", DefaultListenAddress, cfg.Server.ListenAddress)
	}
	if cfg.App.Timezone != DefaultTimezone {
		t.Fatalf("expected default timezone %q, got %q", DefaultTimezone, cfg.App.Timezone)
	}
	if cfg.CopilotDisplayUnit() != DefaultCopilotDisplayUnit {
		t.Fatalf("expected default Copilot display unit %q, got %q", DefaultCopilotDisplayUnit, cfg.CopilotDisplayUnit())
	}
	assertWeekdays(t, cfg.TodayWeekdays(), []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday})
}

func TestLoad_MissingFileReturnsDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "does-not-exist.toml"))
	if err != nil {
		t.Fatalf("load missing file: %v", err)
	}
	if cfg.PollInterval() != DefaultPollInterval {
		t.Fatalf("expected default poll interval, got %v", cfg.PollInterval())
	}
}

func TestLoad_ValidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := `
[activity]
poll_interval = "10s"
idle_threshold = "2m"
mode = "lock_only"

[server]
listen_address = "127.0.0.1:9999"

[app]
timezone = "UTC"
today_weekdays = ["mon", "wed", "fri"]

[copilot]
display_unit = "dollars"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.PollInterval() != 10*time.Second {
		t.Fatalf("expected poll interval 10s, got %v", cfg.PollInterval())
	}
	if cfg.IdleThreshold() != 2*time.Minute {
		t.Fatalf("expected idle threshold 2m, got %v", cfg.IdleThreshold())
	}
	if cfg.ActivityMode() != ActivityModeLockOnly {
		t.Fatalf("expected activity mode %q, got %q", ActivityModeLockOnly, cfg.ActivityMode())
	}
	if cfg.Server.ListenAddress != "127.0.0.1:9999" {
		t.Fatalf("expected listen address 127.0.0.1:9999, got %q", cfg.Server.ListenAddress)
	}
	if cfg.App.Timezone != "UTC" {
		t.Fatalf("expected timezone UTC, got %q", cfg.App.Timezone)
	}
	if cfg.CopilotDisplayUnit() != CopilotDisplayUnitDollars {
		t.Fatalf("expected Copilot display unit %q, got %q", CopilotDisplayUnitDollars, cfg.CopilotDisplayUnit())
	}
	assertWeekdays(t, cfg.TodayWeekdays(), []time.Weekday{time.Monday, time.Wednesday, time.Friday})
}

func TestWriteAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := Config{
		Activity: ActivityConfig{
			PollInterval:  "7s",
			IdleThreshold: "90s",
			Mode:          ActivityModeLockOnly,
		},
		Server: ServerConfig{ListenAddress: "127.0.0.1:1234"},
		App:    AppConfig{Timezone: "Europe/Berlin", TodayWeekdays: []string{"mon", "tue", "wed"}},
	}

	if err := Write(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if loaded.PollInterval() != cfg.PollInterval() {
		t.Fatalf("expected poll interval %v, got %v", cfg.PollInterval(), loaded.PollInterval())
	}
	if loaded.IdleThreshold() != cfg.IdleThreshold() {
		t.Fatalf("expected idle threshold %v, got %v", cfg.IdleThreshold(), loaded.IdleThreshold())
	}
	if loaded.ActivityMode() != cfg.ActivityMode() {
		t.Fatalf("expected activity mode %q, got %q", cfg.ActivityMode(), loaded.ActivityMode())
	}
	if loaded.Server.ListenAddress != cfg.Server.ListenAddress {
		t.Fatalf("expected listen address %q, got %q", cfg.Server.ListenAddress, loaded.Server.ListenAddress)
	}
	if loaded.App.Timezone != cfg.App.Timezone {
		t.Fatalf("expected timezone %q, got %q", cfg.App.Timezone, loaded.App.Timezone)
	}
	assertWeekdays(t, loaded.TodayWeekdays(), []time.Weekday{time.Monday, time.Tuesday, time.Wednesday})
}

func TestValidate_DefaultsValid(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected defaults to be valid: %v", err)
	}
}

func TestValidate_InvalidTimezone(t *testing.T) {
	cfg, _ := Load("")
	cfg.App.Timezone = "Mars/Phobos"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "timezone") {
		t.Fatalf("expected invalid timezone error, got %v", err)
	}
}

func TestValidate_InvalidNavigation(t *testing.T) {
	cfg, _ := Load("")
	cfg.App.Navigation = "bottom"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "navigation") {
		t.Fatalf("expected invalid navigation error, got %v", err)
	}
}

func TestValidate_InvalidTheme(t *testing.T) {
	cfg, _ := Load("")
	cfg.App.Theme = "noir"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "theme") {
		t.Fatalf("expected invalid theme error, got %v", err)
	}
}

func TestValidate_InvalidCopilotDisplayUnit(t *testing.T) {
	cfg, _ := Load("")
	cfg.Copilot.DisplayUnit = "euros"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "display_unit") {
		t.Fatalf("expected invalid Copilot display unit error, got %v", err)
	}
}

func TestCopilotDisplayUnit_DefaultsAndOverride(t *testing.T) {
	cfg, _ := Load("")
	if got := cfg.CopilotDisplayUnit(); got != CopilotDisplayUnitCredits {
		t.Fatalf("default Copilot display unit = %q, want %q", got, CopilotDisplayUnitCredits)
	}
	cfg.Copilot.DisplayUnit = CopilotDisplayUnitDollars
	if got := cfg.CopilotDisplayUnit(); got != CopilotDisplayUnitDollars {
		t.Fatalf("Copilot display unit = %q, want %q", got, CopilotDisplayUnitDollars)
	}
	cfg.Copilot.DisplayUnit = ""
	if got := cfg.CopilotDisplayUnit(); got != CopilotDisplayUnitCredits {
		t.Fatalf("empty Copilot display unit = %q, want %q", got, CopilotDisplayUnitCredits)
	}
}

func TestTheme_DefaultsAndOverride(t *testing.T) {
	cfg, _ := Load("")
	if got := cfg.Theme(); got != "teal" {
		t.Fatalf("default theme = %q, want teal", got)
	}
	cfg.App.Theme = "aurora"
	if got := cfg.Theme(); got != "aurora" {
		t.Fatalf("theme = %q, want aurora", got)
	}
	// Empty or unknown values fall back to the default.
	cfg.App.Theme = ""
	if got := cfg.Theme(); got != "teal" {
		t.Fatalf("empty theme = %q, want teal", got)
	}
}

func TestNavigationLayout_DefaultsAndOverride(t *testing.T) {
	cfg, _ := Load("")
	if got := cfg.NavigationLayout(); got != "top" {
		t.Fatalf("default navigation = %q, want top", got)
	}
	cfg.App.Navigation = "side"
	if got := cfg.NavigationLayout(); got != "side" {
		t.Fatalf("navigation = %q, want side", got)
	}
	// Empty or unknown values fall back to the default.
	cfg.App.Navigation = ""
	if got := cfg.NavigationLayout(); got != "top" {
		t.Fatalf("empty navigation = %q, want top", got)
	}
}

func TestValidate_InvalidTodayWeekdays(t *testing.T) {
	tests := []struct {
		name     string
		weekdays []string
		errSub   string
	}{
		{name: "empty", weekdays: []string{}, errSub: "today_weekdays"},
		{name: "unknown", weekdays: []string{"mon", "monday"}, errSub: "monday"},
		{name: "duplicate", weekdays: []string{"mon", "mon"}, errSub: "duplicate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := Load("")
			cfg.App.TodayWeekdays = tt.weekdays
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), tt.errSub) {
				t.Fatalf("expected error containing %q, got %v", tt.errSub, err)
			}
		})
	}
}

func TestValidate_InvalidDurations(t *testing.T) {
	tests := []struct {
		name   string
		setup  func(*Config)
		errSub string
	}{
		{
			name: "zero poll interval",
			setup: func(c *Config) {
				c.Activity.PollInterval = "0s"
			},
			errSub: "poll_interval",
		},
		{
			name: "negative idle threshold",
			setup: func(c *Config) {
				c.Activity.IdleThreshold = "-1m"
			},
			errSub: "idle_threshold",
		},
		{
			name: "invalid activity mode",
			setup: func(c *Config) {
				c.Activity.Mode = "idle_only"
			},
			errSub: "activity mode",
		},
		{
			name: "empty listen address",
			setup: func(c *Config) {
				c.Server.ListenAddress = ""
			},
			errSub: "listen_address",
		},
		{
			name: "unparsable poll interval",
			setup: func(c *Config) {
				c.Activity.PollInterval = "5 seconds"
			},
			errSub: "poll_interval",
		},
		{
			name: "idle threshold without unit",
			setup: func(c *Config) {
				c.Activity.IdleThreshold = "300"
			},
			errSub: "idle_threshold",
		},
		{
			name: "unparsable copilot fetch interval",
			setup: func(c *Config) {
				c.Copilot.FetchInterval = "hourly"
			},
			errSub: "fetch_interval",
		},
		{
			name: "listen address without port",
			setup: func(c *Config) {
				c.Server.ListenAddress = "127.0.0.1"
			},
			errSub: "listen_address",
		},
		{
			name: "listen address with invalid port",
			setup: func(c *Config) {
				c.Server.ListenAddress = "127.0.0.1:87870"
			},
			errSub: "listen_address",
		},
		{
			name: "negative copilot daily limit",
			setup: func(c *Config) {
				c.Copilot.DailyLimit = -1
			},
			errSub: "daily_limit",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := Load("")
			tt.setup(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tt.errSub) {
				t.Fatalf("expected error containing %q, got %v", tt.errSub, err)
			}
		})
	}
}

func TestDefaultPaths(t *testing.T) {
	paths, err := DefaultPaths()
	if err != nil {
		t.Fatalf("default paths: %v", err)
	}
	if !strings.Contains(paths.ConfigDir, AppName) {
		t.Fatalf("expected config dir to contain %q, got %q", AppName, paths.ConfigDir)
	}
	if !strings.Contains(paths.DataDir, AppName) {
		t.Fatalf("expected data dir to contain %q, got %q", AppName, paths.DataDir)
	}
}

func assertWeekdays(t *testing.T, got, want []time.Weekday) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("expected weekdays %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected weekdays %v, got %v", want, got)
		}
	}
}
