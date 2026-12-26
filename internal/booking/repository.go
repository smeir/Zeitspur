// Package booking manages day booking state and the manual Booking Day.
package booking

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/smeir/zeitspur/internal/clock"
)

// DayStatus represents the booking state of a single calendar day.
type DayStatus struct {
	WorkDate  string
	Booked    bool
	BookedAt  *time.Time
	UpdatedAt time.Time
}

// Repository provides persistence for booking state.
type Repository struct {
	db  *sql.DB
	clk clock.Clock
}

// NewRepository creates a booking repository.
func NewRepository(db *sql.DB, clk clock.Clock) *Repository {
	return &Repository{db: db, clk: clk}
}

// GetDay returns the booking status for a day, or an unbooked default if none
// is stored.
func (r *Repository) GetDay(ctx context.Context, date string) (*DayStatus, error) {
	row := r.db.QueryRowContext(ctx, `
		SELECT work_date, booked, booked_at, updated_at
		FROM day_status WHERE work_date = ?
	`, date)
	var ds DayStatus
	var bookedAt sql.NullString
	var updatedAt string
	err := row.Scan(&ds.WorkDate, &ds.Booked, &bookedAt, &updatedAt)
	if err == sql.ErrNoRows {
		return &DayStatus{WorkDate: date, Booked: false}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := ds.setTimestamps(bookedAt, updatedAt); err != nil {
		return nil, err
	}
	return &ds, nil
}

// SetBooked sets the booked flag for a day.
func (r *Repository) SetBooked(ctx context.Context, date string, booked bool) error {
	now := r.clk.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO day_status (work_date, booked, booked_at, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(work_date) DO UPDATE SET
			booked = excluded.booked,
			booked_at = CASE WHEN excluded.booked = 1 THEN COALESCE(day_status.booked_at, excluded.updated_at) ELSE NULL END,
			updated_at = excluded.updated_at
	`, date, booked, now, now)
	return err
}

// GetBookingDay returns the manually configured Booking Day, if any.
func (r *Repository) GetBookingDay(ctx context.Context) (*time.Time, error) {
	row := r.db.QueryRowContext(ctx, `SELECT current_booking_day FROM booking_settings WHERE id = 1`)
	var s sql.NullString
	if err := row.Scan(&s); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	if !s.Valid {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", s.String)
	if err != nil {
		return nil, fmt.Errorf("parse booking day: %w", err)
	}
	return &t, nil
}

// SetBookingDay sets the Booking Day.
func (r *Repository) SetBookingDay(ctx context.Context, day time.Time) error {
	dateStr := day.Format("2006-01-02")
	now := r.clk.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO booking_settings (id, current_booking_day, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			current_booking_day = excluded.current_booking_day,
			updated_at = excluded.updated_at
	`, dateStr, now)
	return err
}

// ClearBookingDay removes the Booking Day.
func (r *Repository) ClearBookingDay(ctx context.Context) error {
	now := r.clk.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO booking_settings (id, current_booking_day, updated_at)
		VALUES (1, NULL, ?)
		ON CONFLICT(id) DO UPDATE SET
			current_booking_day = NULL,
			updated_at = excluded.updated_at
	`, now)
	return err
}

// ListDaysInRange returns all day_status rows for a date range.
func (r *Repository) ListDaysInRange(ctx context.Context, start, end string) ([]*DayStatus, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT work_date, booked, booked_at, updated_at
		FROM day_status
		WHERE work_date >= ? AND work_date <= ?
		ORDER BY work_date ASC
	`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*DayStatus
	for rows.Next() {
		var ds DayStatus
		var bookedAt sql.NullString
		var updatedAt string
		if err := rows.Scan(&ds.WorkDate, &ds.Booked, &bookedAt, &updatedAt); err != nil {
			return nil, err
		}
		if err := ds.setTimestamps(bookedAt, updatedAt); err != nil {
			return nil, err
		}
		result = append(result, &ds)
	}
	return result, rows.Err()
}

// setTimestamps parses the stored booked_at and updated_at columns.
func (ds *DayStatus) setTimestamps(bookedAt sql.NullString, updatedAt string) error {
	if bookedAt.Valid {
		t, err := time.Parse(time.RFC3339Nano, bookedAt.String)
		if err != nil {
			return fmt.Errorf("parse booked_at %q: %w", bookedAt.String, err)
		}
		ds.BookedAt = &t
	}
	t, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return fmt.Errorf("parse updated_at %q: %w", updatedAt, err)
	}
	ds.UpdatedAt = t
	return nil
}
