package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/smeir/zeitspur/internal/activity"
	"github.com/smeir/zeitspur/internal/booking"
	"github.com/smeir/zeitspur/internal/clock"
	"github.com/smeir/zeitspur/internal/config"
	"github.com/smeir/zeitspur/internal/copilot"
	"github.com/smeir/zeitspur/internal/database"
	"github.com/smeir/zeitspur/internal/i18n"
	"github.com/smeir/zeitspur/internal/systemd"
	"github.com/smeir/zeitspur/internal/timeline"
	"github.com/smeir/zeitspur/internal/timeutil"
	"github.com/smeir/zeitspur/web"
)

// version is set at link time via -ldflags for release builds.
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	switch cmd {
	case "version":
		fmt.Println(version)
	case "serve":
		if err := runServe(); err != nil {
			slog.Error("serve failed", "error", err)
			os.Exit(1)
		}
	case "status":
		if err := runStatus(); err != nil {
			slog.Error("status failed", "error", err)
			os.Exit(1)
		}
	case "open":
		if err := runOpen(); err != nil {
			slog.Error("open failed", "error", err)
			os.Exit(1)
		}
	case "install":
		if err := runInstall(); err != nil {
			slog.Error("install failed", "error", err)
			os.Exit(1)
		}
	case "uninstall":
		if err := runUninstall(); err != nil {
			slog.Error("uninstall failed", "error", err)
			os.Exit(1)
		}
	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, "Usage: zeitspur <serve|status|open|install|uninstall|version>\n")
}

// providerTimeout bounds one state query so a hanging D-Bus service blocks
// neither the engine nor the web UI.
const providerTimeout = 5 * time.Second

// autoProvider picks a provider on first use and again after a failure. The
// engine and the HTTP handlers share it, so mu guards current.
type autoProvider struct {
	idleThreshold time.Duration
	activityMode  string

	mu      sync.Mutex
	current activity.ActivityProvider
}

func (a *autoProvider) Name() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current != nil {
		return a.current.Name()
	}
	return "auto"
}

func (a *autoProvider) CurrentState(ctx context.Context) (activity.ActivityState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		provider, err := a.connect()
		if err != nil {
			return activity.ActivityUnknown, fmt.Errorf("no activity provider available: %w", err)
		}
		a.current = provider
	}

	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	state, err := a.current.CurrentState(ctx)
	if err != nil {
		// Drop the broken provider; the state error is the one to report.
		_ = a.current.Close()
		a.current = nil
		return activity.ActivityUnknown, err
	}
	return state, nil
}

// connect returns a provider for the configured mode. It returns a literal nil
// on failure: a nil *GNOMEProvider in the interface would not compare as nil.
func (a *autoProvider) connect() (activity.ActivityProvider, error) {
	if a.activityMode == config.ActivityModeLockOnly {
		p, err := activity.NewLockOnlyProvider()
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	gnome, gnomeErr := activity.NewGNOMEProvider(a.idleThreshold)
	if gnomeErr == nil {
		return gnome, nil
	}
	freedesktop, err := activity.NewFreedesktopProvider(a.idleThreshold)
	if err != nil {
		return nil, errors.Join(gnomeErr, err)
	}
	return freedesktop, nil
}

func (a *autoProvider) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == nil {
		return nil
	}
	err := a.current.Close()
	a.current = nil
	return err
}

func setup() (config.Config, config.Paths, *sql.DB, activity.ActivityProvider, error) {
	paths, err := config.DefaultPaths()
	if err != nil {
		return config.Config{}, config.Paths{}, nil, nil, err
	}
	if err := paths.EnsureDirs(); err != nil {
		return config.Config{}, config.Paths{}, nil, nil, err
	}

	cfg, err := config.Load(paths.ConfigFile)
	if err != nil {
		return config.Config{}, config.Paths{}, nil, nil, err
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, config.Paths{}, nil, nil, err
	}

	db, err := database.Open(paths.DBFile)
	if err != nil {
		return config.Config{}, config.Paths{}, nil, nil, err
	}

	ctx := context.Background()
	if err := database.Migrate(ctx, db); err != nil {
		// The migration error is the one to report.
		_ = db.Close()
		return config.Config{}, config.Paths{}, nil, nil, err
	}

	provider := &autoProvider{idleThreshold: cfg.IdleThreshold(), activityMode: cfg.ActivityMode()}

	return cfg, paths, db, provider, nil
}

func runServe() error {
	cfg, paths, db, provider, err := setup()
	if err != nil {
		return err
	}
	defer db.Close()
	defer provider.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cleanup, err := ensureSingleInstance(paths.DBFile)
	if err != nil {
		return err
	}
	defer cleanup()

	// The clock carries the configured timezone, so the engine assigns work to
	// the same calendar days as the web UI.
	clk := clock.System{Location: cfg.Location()}

	var copilotFetcher *copilot.Fetcher
	if cfg.CopilotEnabled() {
		copilotRepo := copilot.NewRepository(db)
		copilotProvider := copilot.NewGHCLIProvider(cfg.CopilotGHPath())
		copilotFetcher = copilot.NewFetcher(copilotRepo, copilotProvider, clk, cfg.CopilotInterval())

		if limit := cfg.CopilotDailyLimit(); limit > 0 {
			var notifier copilot.Notifier = copilot.LogNotifier{}
			if n, err := copilot.NewFreedesktopNotifier(config.AppName); err != nil {
				slog.Warn("copilot: desktop notifications unavailable, falling back to log", "error", err)
			} else {
				notifier = n
			}
			state := copilot.NewStateStore(db)
			alerter := copilot.NewAlerter(copilotRepo, state, notifier, clk, cfg.Location(), limit, copilotMessageBuilder(cfg))
			defer alerter.Close()
			copilotFetcher.WithAlerter(alerter)
			slog.Info("copilot daily-limit alerts enabled", "limit", limit)
		} else {
			slog.Info("copilot daily-limit alerts disabled (limit=0)")
		}
		slog.Info("copilot tracking enabled", "interval", cfg.CopilotInterval())
	} else {
		slog.Info("copilot tracking disabled")
	}

	server, err := web.NewServer(db, cfg, paths, provider, clk, version)
	if err != nil {
		return err
	}

	// Bind before tracking starts, so a taken port leaves no events behind.
	listener, err := net.Listen("tcp", server.ListenAddress())
	if err != nil {
		return err
	}

	srv := &http.Server{
		Handler:      server,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// Serve returns as soon as the shutdown begins. Wait for the background
	// work before the deferred calls above close the database: the engine still
	// writes the final suspend event.
	var background sync.WaitGroup
	defer func() {
		stop()
		background.Wait()
	}()

	engine := activity.NewEngine(db, provider, clk, cfg.IdleThreshold(), cfg.PollInterval())
	background.Go(func() {
		if err := engine.Run(ctx); err != nil {
			slog.Error("activity engine stopped", "error", err)
		}
	})
	if copilotFetcher != nil {
		background.Go(func() {
			if err := copilotFetcher.Run(ctx); err != nil {
				slog.Error("copilot fetcher stopped", "error", err)
			}
		})
	}
	background.Go(func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("http server shutdown failed", "error", err)
		}
	})

	slog.Info("zeitspur serving", "address", server.ListenAddress())
	if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runStatus() error {
	cfg, paths, db, provider, err := setup()
	if err != nil {
		return err
	}
	defer db.Close()
	defer provider.Close()

	ctx := context.Background()
	clk := clock.System{Location: cfg.Location()}
	date := clk.Now().Format("2006-01-02")

	state, err := provider.CurrentState(ctx)
	if err != nil {
		slog.Error("current state failed", "error", err)
		state = activity.ActivityUnknown
	}

	tsvc := timeline.NewService(db)
	sum, err := tsvc.Day(ctx, date)
	if err != nil {
		slog.Error("timeline day failed", "error", err)
		sum = &timeline.DaySummary{Date: date}
	}

	br := booking.NewRepository(db, clk)
	status, err := br.GetDay(ctx, date)
	if err != nil {
		slog.Error("booking status failed", "error", err)
		status = &booking.DayStatus{WorkDate: date}
	}

	fmt.Printf("Status:        %s\n", state)
	fmt.Printf("Today:         %s\n", date)
	fmt.Printf("Worked:        %s\n", timeutil.FormatMinutes(sum.WorkedMinutes))
	fmt.Printf("Pause:         %s\n", timeutil.FormatMinutes(sum.PauseMinutes))
	fmt.Printf("Booked:        %v\n", status.Booked)
	fmt.Printf("Database:      %s\n", paths.DBFile)
	fmt.Printf("Config:        %s\n", paths.ConfigFile)
	return nil
}

func runOpen() error {
	cfg, _, db, _, err := setup()
	if err != nil {
		return err
	}
	defer db.Close()
	url := "http://" + cfg.Server.ListenAddress
	return exec.Command("xdg-open", url).Start()
}

func runInstall() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return systemd.Install(exe)
}

func runUninstall() error {
	return systemd.Uninstall()
}

// ensureSingleInstance prevents multiple daemons from writing to the same
// database. The kernel drops the file lock when the process ends, so a PID file
// left by a crash cannot block the next start, even if its PID was reused.
func ensureSingleInstance(dbPath string) (func(), error) {
	f, err := os.OpenFile(dbPath+".pid", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open pid file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			pid, _ := io.ReadAll(io.LimitReader(f, 32))
			return nil, fmt.Errorf("another zeitspur instance is already running (pid %s)", strings.TrimSpace(string(pid)))
		}
		return nil, fmt.Errorf("lock pid file: %w", err)
	}
	// The PID is only informative; the lock is what counts.
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("truncate pid file: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d", os.Getpid()); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("write pid file: %w", err)
	}
	// Keep the file: removing it would let a second process lock a new one.
	return func() { _ = f.Close() }, nil
}

// copilotMessageBuilder returns a closure that builds localized notification
// text from the configured language. The capture package must not import i18n
// (boundary rule), so the strings are built here in the cmd layer.
func copilotMessageBuilder(cfg config.Config) copilot.MessageBuilder {
	catalog := i18n.NewCatalog()
	locale := i18n.ParseLocale(cfg.App.Language)
	return func(consumed float64, limit int) (string, string) {
		title := catalog.T(locale, "CopilotNotifyTitle")
		bodyKey := "CopilotNotifyBody"
		values := map[string]any{
			"Consumed": fmt.Sprintf("%.0f", consumed),
			"Limit":    limit,
		}
		if cfg.CopilotDisplayUnit() == config.CopilotDisplayUnitDollars {
			bodyKey = "CopilotNotifyBodyDollars"
			values["Consumed"] = fmt.Sprintf("$%.2f", copilot.CreditsToDollars(consumed))
			values["Limit"] = fmt.Sprintf("$%.2f", copilot.CreditsToDollars(float64(limit)))
		}
		body := catalog.Tf(locale, bodyKey, values)
		return title, body
	}
}
