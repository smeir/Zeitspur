package activity

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/godbus/dbus/v5"
)

type logindChecker struct {
	sysConn     *dbus.Conn
	sessionPath dbus.ObjectPath
}

// optionalLogindChecker returns a logind checker, or nil when logind is not
// reachable. Providers then cannot detect a locked screen and report idle time
// only.
func optionalLogindChecker() *logindChecker {
	checker, err := newLogindChecker()
	if err != nil {
		slog.Warn("logind lock state unavailable, screen locks are not detected", "error", err)
		return nil
	}
	return checker
}

func newLogindChecker() (*logindChecker, error) {
	sysConn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbusProbeTimeout)
	defer cancel()
	sessionPath, err := findSession(ctx, sysConn)
	if err != nil {
		_ = sysConn.Close()
		return nil, err
	}
	return &logindChecker{sysConn: sysConn, sessionPath: sessionPath}, nil
}

// findSession returns the logind session whose lock state counts. A systemd
// user service belongs to no session, so it uses the user's display session.
// Picking any session of the user could hit an SSH or TTY login, which never
// reports a locked screen.
func findSession(ctx context.Context, conn *dbus.Conn) (dbus.ObjectPath, error) {
	const service = "org.freedesktop.login1"
	manager := conn.Object(service, "/org/freedesktop/login1")

	var sessionPath dbus.ObjectPath
	if err := manager.CallWithContext(ctx, service+".Manager.GetSessionByPID", 0, uint32(os.Getpid())).Store(&sessionPath); err == nil {
		return sessionPath, nil
	}

	var userPath dbus.ObjectPath
	if err := manager.CallWithContext(ctx, service+".Manager.GetUser", 0, uint32(os.Getuid())).Store(&userPath); err != nil {
		return "", fmt.Errorf("look up logind user: %w", err)
	}
	var display struct {
		ID   string
		Path dbus.ObjectPath
	}
	if err := conn.Object(service, userPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, service+".User", "Display").Store(&display); err != nil {
		return "", fmt.Errorf("read display session: %w", err)
	}
	if display.ID == "" {
		return "", errors.New("no graphical logind session found")
	}
	return display.Path, nil
}

func (c *logindChecker) isLocked(ctx context.Context) (bool, error) {
	if c == nil || c.sysConn == nil {
		return false, errors.New("closed")
	}

	locked, err := c.lockedHint(ctx)
	if err == nil {
		return locked, nil
	}
	// The session is gone after a logout. Follow the user to the new one.
	sessionPath, findErr := findSession(ctx, c.sysConn)
	if findErr != nil || sessionPath == c.sessionPath {
		return false, err
	}
	c.sessionPath = sessionPath
	return c.lockedHint(ctx)
}

func (c *logindChecker) lockedHint(ctx context.Context) (bool, error) {
	var locked bool
	err := c.sysConn.Object("org.freedesktop.login1", c.sessionPath).
		CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, "org.freedesktop.login1.Session", "LockedHint").
		Store(&locked)
	if err != nil {
		return false, fmt.Errorf("read lock state: %w", err)
	}
	return locked, nil
}

func (c *logindChecker) Close() error {
	if c != nil && c.sysConn != nil {
		return c.sysConn.Close()
	}
	return nil
}

// sleepWatcher subscribes to logind's PrepareForSleep signal so the engine
// learns about suspend/resume the moment they happen, instead of only
// inferring them after the fact from a gap between poll ticks. It is a
// best-effort addition: if the system bus or logind is unavailable,
// newSleepWatcher returns an error and callers fall back to the polling-based
// gap detection in Engine.tick, which still catches missed or undelivered
// signals.
type sleepWatcher struct {
	conn *dbus.Conn
	c    chan bool
}

// newSleepWatcher connects to the system bus and subscribes to
// org.freedesktop.login1.Manager.PrepareForSleep. The signal fires with
// argument true shortly before the system suspends and false right after it
// resumes.
func newSleepWatcher() (*sleepWatcher, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}

	err = conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.login1.Manager"),
		dbus.WithMatchMember("PrepareForSleep"),
	)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	// Buffered so a burst (e.g. a quick sleep/wake or a duplicate signal)
	// never blocks the D-Bus dispatch goroutine below.
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)

	w := &sleepWatcher{conn: conn, c: make(chan bool, 8)}
	go w.forward(signals)
	return w, nil
}

// forward decodes PrepareForSleep signals and republishes them on w.c. Godbus
// closes the signals channel when conn is closed, which ends this goroutine.
func (w *sleepWatcher) forward(signals chan *dbus.Signal) {
	for sig := range signals {
		if sig.Name != "org.freedesktop.login1.Manager.PrepareForSleep" || len(sig.Body) == 0 {
			continue
		}
		aboutToSleep, ok := sig.Body[0].(bool)
		if !ok {
			continue
		}
		select {
		case w.c <- aboutToSleep:
		default:
			// Nobody is reading anymore (engine shutting down); drop rather
			// than block forever.
		}
	}
}

// Events returns true shortly before the system suspends and false right
// after it resumes.
func (w *sleepWatcher) Events() <-chan bool { return w.c }

// Close stops watching and releases the D-Bus connection.
func (w *sleepWatcher) Close() error {
	if w == nil || w.conn == nil {
		return nil
	}
	return w.conn.Close()
}
