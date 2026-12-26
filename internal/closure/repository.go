// Package closure implements manual booking-period closure with immutable snapshots.
package closure

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/smeir/zeitspur/internal/booking"
	"github.com/smeir/zeitspur/internal/clock"
)

// lockTimeout is the age after which a closure lock counts as abandoned. A
// closure takes milliseconds, so an older lock belongs to a dead process.
const lockTimeout = time.Minute

// Closure represents an immutable booking-period closure record.
type Closure struct {
	ID                     int
	PeriodStart            string
	PeriodEnd              string
	BookingDay             string
	PeriodStartObj         time.Time
	PeriodEndObj           time.Time
	BookingDayObj          time.Time
	ClosedAt               time.Time
	TrackedWorkdayCount    int
	BookedWorkdayCount     int
	UnbookedWorkdayCount   int
	TrackedMinutesSnapshot int
	Days                   []ClosureDay
}

// ClosureDay is a snapshot of a single day at closure time.
type ClosureDay struct {
	ID             int
	ClosureID      int
	WorkDate       string
	DateObj        time.Time
	BookedSnapshot bool
	TrackedMinutes int
}

// DaySummary is used to compute a closure.
type DaySummary struct {
	Date           string
	Booked         bool
	TrackedMinutes int
}

// Repository provides persistence for closures.
type Repository struct {
	db  *sql.DB
	clk clock.Clock
}

// NewRepository creates a closure repository.
func NewRepository(db *sql.DB, clk clock.Clock) *Repository {
	return &Repository{db: db, clk: clk}
}

// LastClosure returns the most recent closure, if any.
func (r *Repository) LastClosure(ctx context.Context) (*Closure, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT id, period_start, period_end, booking_day, closed_at,
			tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot
		FROM booking_closures
		ORDER BY closed_at DESC
		LIMIT 1
	`)
	return r.scanClosure(row)
}

// List returns all closures ordered by closed_at descending.
func (r *Repository) List(ctx context.Context) ([]Closure, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, period_start, period_end, booking_day, closed_at,
			tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot
		FROM booking_closures
		ORDER BY closed_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var closures []Closure
	for rows.Next() {
		c, err := r.scanClosure(rows)
		if err != nil {
			return nil, err
		}
		closures = append(closures, *c)
	}
	return closures, rows.Err()
}

// Get returns a closure by ID including its day snapshot, or nil if it does not
// exist.
func (r *Repository) Get(ctx context.Context, id int) (*Closure, error) {
	c, err := r.scanClosure(r.db.QueryRowContext(ctx, `
		SELECT id, period_start, period_end, booking_day, closed_at,
			tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot
		FROM booking_closures WHERE id = ?
	`, id))
	if err != nil || c == nil {
		return nil, err
	}
	days, err := r.listDays(ctx, id)
	if err != nil {
		return nil, err
	}
	c.Days = days
	return c, nil
}

// Create stores a new closure and its day snapshot within a transaction.
func (r *Repository) Create(ctx context.Context, bookingDay string, days []DaySummary) (*Closure, error) {
	if len(days) == 0 {
		return nil, fmt.Errorf("no days to close")
	}

	periodStart := days[0].Date
	periodEnd := days[len(days)-1].Date

	var tracked, booked, unbooked, totalMinutes int
	for _, d := range days {
		tracked++
		totalMinutes += d.TrackedMinutes
		if d.Booked {
			booked++
		} else {
			unbooked++
		}
	}

	closedAt := r.clk.Now().UTC()

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO booking_closures
			(period_start, period_end, booking_day, closed_at,
			 tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, periodStart, periodEnd, bookingDay, closedAt.Format(time.RFC3339Nano),
		tracked, booked, unbooked, totalMinutes)
	if err != nil {
		return nil, fmt.Errorf("insert closure: %w", err)
	}

	closureID64, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("last insert id: %w", err)
	}
	closureID := int(closureID64)

	for _, d := range days {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO booking_closure_days
				(closure_id, work_date, booked_snapshot, tracked_minutes_snapshot, day_revision_snapshot)
			VALUES (?, ?, ?, ?, 0)
		`, closureID, d.Date, d.Booked, d.TrackedMinutes)
		if err != nil {
			return nil, fmt.Errorf("insert closure day: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return r.Get(ctx, closureID)
}

// AcquireLock attempts to acquire the closure lock. A lock older than
// lockTimeout is replaced.
func (r *Repository) AcquireLock(ctx context.Context) (bool, error) {
	_, err := r.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS closure_lock (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			locked_at TEXT NOT NULL
		)
	`)
	if err != nil {
		return false, err
	}
	now := r.clk.Now().UTC()
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO closure_lock (id, locked_at) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET locked_at = excluded.locked_at
		WHERE closure_lock.locked_at < ?
	`, now.Format(time.RFC3339Nano), now.Add(-lockTimeout).Format(time.RFC3339Nano))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseLock releases the closure lock.
func (r *Repository) ReleaseLock(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM closure_lock WHERE id = 1`)
	return err
}

// PeriodStart returns the first day of the next open booking period.
// If a closure exists, it is the day after the last closure's period end.
// Otherwise it falls back to the earliest work block date, or the booking day itself.
func (r *Repository) PeriodStart(ctx context.Context, bookingDay time.Time) (time.Time, error) {
	last, err := r.LastClosure(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("last closure: %w", err)
	}
	if last != nil {
		end, err := time.Parse("2006-01-02", last.PeriodEnd)
		if err != nil {
			return time.Time{}, fmt.Errorf("parse period end: %w", err)
		}
		return end.AddDate(0, 0, 1), nil
	}

	row := r.db.QueryRowContext(ctx, `SELECT MIN(work_date) FROM work_blocks WHERE status != 'deleted'`)
	var minDate sql.NullString
	if err := row.Scan(&minDate); err != nil {
		return time.Time{}, fmt.Errorf("min work date: %w", err)
	}
	if minDate.Valid {
		d, err := time.Parse("2006-01-02", minDate.String)
		if err != nil {
			return time.Time{}, fmt.Errorf("parse min work date: %w", err)
		}
		return d, nil
	}
	return bookingDay, nil
}

// HasDifferenceSinceClosure reports whether booked flags differ from the snapshot.
func (r *Repository) HasDifferenceSinceClosure(ctx context.Context, closureID int, statuses []*booking.DayStatus) (bool, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT work_date, booked_snapshot
		FROM booking_closure_days
		WHERE closure_id = ?
	`, closureID)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	snapshot := make(map[string]struct {
		booked bool
	})
	for rows.Next() {
		var date string
		var booked bool
		if err := rows.Scan(&date, &booked); err != nil {
			return false, err
		}
		snapshot[date] = struct {
			booked bool
		}{booked: booked}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}

	for _, ds := range statuses {
		s, ok := snapshot[ds.WorkDate]
		if !ok {
			return true, nil
		}
		if s.booked != ds.Booked {
			return true, nil
		}
	}
	return false, nil
}

func (r *Repository) scanClosure(row interface{ Scan(...any) error }) (*Closure, error) {
	var c Closure
	var closedAt string
	err := row.Scan(&c.ID, &c.PeriodStart, &c.PeriodEnd, &c.BookingDay, &closedAt,
		&c.TrackedWorkdayCount, &c.BookedWorkdayCount, &c.UnbookedWorkdayCount, &c.TrackedMinutesSnapshot)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if c.ClosedAt, err = time.Parse(time.RFC3339Nano, closedAt); err != nil {
		return nil, fmt.Errorf("parse closed_at %q: %w", closedAt, err)
	}
	if c.PeriodStartObj, err = time.Parse("2006-01-02", c.PeriodStart); err != nil {
		return nil, fmt.Errorf("parse period_start %q: %w", c.PeriodStart, err)
	}
	if c.PeriodEndObj, err = time.Parse("2006-01-02", c.PeriodEnd); err != nil {
		return nil, fmt.Errorf("parse period_end %q: %w", c.PeriodEnd, err)
	}
	if c.BookingDayObj, err = time.Parse("2006-01-02", c.BookingDay); err != nil {
		return nil, fmt.Errorf("parse booking_day %q: %w", c.BookingDay, err)
	}
	return &c, nil
}

func (r *Repository) listDays(ctx context.Context, closureID int) ([]ClosureDay, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, closure_id, work_date, booked_snapshot, tracked_minutes_snapshot
		FROM booking_closure_days
		WHERE closure_id = ?
		ORDER BY work_date ASC
	`, closureID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var days []ClosureDay
	for rows.Next() {
		var d ClosureDay
		if err := rows.Scan(&d.ID, &d.ClosureID, &d.WorkDate, &d.BookedSnapshot, &d.TrackedMinutes); err != nil {
			return nil, err
		}
		if d.DateObj, err = time.Parse("2006-01-02", d.WorkDate); err != nil {
			return nil, fmt.Errorf("parse closure day work_date %q: %w", d.WorkDate, err)
		}
		days = append(days, d)
	}
	return days, rows.Err()
}
