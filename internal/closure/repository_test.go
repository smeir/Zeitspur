package closure

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/smeir/zeitspur/internal/booking"
	"github.com/smeir/zeitspur/internal/clock"
	"github.com/smeir/zeitspur/internal/database"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := database.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(context.Background(), db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func insertWorkBlock(t *testing.T, db *sql.DB, workDate, startedAt, endedAt string) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
		INSERT INTO work_blocks (work_date, started_at, ended_at, source, status, created_at, updated_at)
		VALUES (?, ?, ?, 'test', 'active', ?, ?)
	`, workDate, startedAt, endedAt, startedAt, endedAt)
	if err != nil {
		t.Fatalf("insert work block: %v", err)
	}
}

func TestRepository_CreateAndSnapshot(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	br := booking.NewRepository(db, clock.System{})
	_ = br.SetBooked(context.Background(), "2026-06-10", true)
	_ = br.SetBooked(context.Background(), "2026-06-11", false)

	days := []DaySummary{
		{Date: "2026-06-10", Booked: true, TrackedMinutes: 480},
		{Date: "2026-06-11", Booked: false, TrackedMinutes: 240},
	}

	cr := NewRepository(db, clock.System{})
	closure, err := cr.Create(context.Background(), "2026-06-11", days)
	if err != nil {
		t.Fatalf("create closure: %v", err)
	}

	if closure.TrackedWorkdayCount != 2 {
		t.Fatalf("expected 2 workdays, got %d", closure.TrackedWorkdayCount)
	}
	if closure.BookedWorkdayCount != 1 {
		t.Fatalf("expected 1 booked, got %d", closure.BookedWorkdayCount)
	}
	if len(closure.Days) != 2 {
		t.Fatalf("expected 2 snapshot days, got %d", len(closure.Days))
	}
}

func TestRepository_DifferenceDetection(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	br := booking.NewRepository(db, clock.System{})
	_ = br.SetBooked(context.Background(), "2026-06-10", true)

	days := []DaySummary{
		{Date: "2026-06-10", Booked: true, TrackedMinutes: 480},
	}

	cr := NewRepository(db, clock.System{})
	closure, err := cr.Create(context.Background(), "2026-06-10", days)
	if err != nil {
		t.Fatalf("create closure: %v", err)
	}

	_ = br.SetBooked(context.Background(), "2026-06-10", false)
	statuses, _ := br.ListDaysInRange(context.Background(), "2026-06-10", "2026-06-10")

	differs, err := cr.HasDifferenceSinceClosure(context.Background(), closure.ID, statuses)
	if err != nil {
		t.Fatalf("difference check: %v", err)
	}
	if !differs {
		t.Fatal("expected difference")
	}
}

func TestRepository_ConcurrentLock(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cr := NewRepository(db, clock.System{})
	locked, err := cr.AcquireLock(context.Background())
	if err != nil || !locked {
		t.Fatalf("first lock failed: %v", err)
	}

	locked2, err := cr.AcquireLock(context.Background())
	if err != nil {
		t.Fatalf("second lock error: %v", err)
	}
	if locked2 {
		t.Fatal("expected second lock to fail")
	}

	_ = cr.ReleaseLock(context.Background())
}

func TestRepository_PeriodStart_AfterLastClosure(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cr := NewRepository(db, clock.System{})
	_, err := cr.Create(context.Background(), "2026-06-10", []DaySummary{
		{Date: "2026-06-01", Booked: true, TrackedMinutes: 480},
		{Date: "2026-06-10", Booked: true, TrackedMinutes: 480},
	})
	if err != nil {
		t.Fatalf("create closure: %v", err)
	}

	bookingDay := time.Date(2026, 6, 25, 0, 0, 0, 0, time.UTC)
	got, err := cr.PeriodStart(context.Background(), bookingDay)
	if err != nil {
		t.Fatalf("period start: %v", err)
	}
	if got.Format("2006-01-02") != "2026-06-11" {
		t.Fatalf("expected period start 2026-06-11, got %s", got.Format("2006-01-02"))
	}
}

func TestRepository_PeriodStart_FromEarliestWorkBlock(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	insertWorkBlock(t, db, "2026-05-12", "2026-05-12T08:00:00Z", "2026-05-12T16:00:00Z")
	insertWorkBlock(t, db, "2026-05-15", "2026-05-15T08:00:00Z", "2026-05-15T16:00:00Z")

	cr := NewRepository(db, clock.System{})
	bookingDay := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	got, err := cr.PeriodStart(context.Background(), bookingDay)
	if err != nil {
		t.Fatalf("period start: %v", err)
	}
	if got.Format("2006-01-02") != "2026-05-12" {
		t.Fatalf("expected period start 2026-05-12, got %s", got.Format("2006-01-02"))
	}
}

func TestRepository_PeriodStart_FallbackToBookingDay(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	cr := NewRepository(db, clock.System{})
	bookingDay := time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC)
	got, err := cr.PeriodStart(context.Background(), bookingDay)
	if err != nil {
		t.Fatalf("period start: %v", err)
	}
	if got.Format("2006-01-02") != "2026-04-30" {
		t.Fatalf("expected period start 2026-04-30, got %s", got.Format("2006-01-02"))
	}
}

func TestRepository_CorruptClosedAtReturnsError(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO booking_closures (period_start, period_end, booking_day, closed_at,
			tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot)
		VALUES ('2026-06-01', '2026-06-30', '2026-06-30', 'not-a-time', 0, 0, 0, 0)
	`); err != nil {
		t.Fatalf("insert closure: %v", err)
	}
	if _, err := NewRepository(db, clock.System{}).List(ctx); err == nil {
		t.Error("expected error for corrupt closed_at")
	}
}

func TestRepository_GetUnknownIDReturnsNil(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	c, err := NewRepository(db, clock.System{}).Get(context.Background(), 999)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if c != nil {
		t.Fatalf("got closure %+v, want nil", c)
	}
}

// TestRepository_StaleLockIsReplaced covers a process that died while it held
// the lock; without expiry every later closure would be refused.
func TestRepository_StaleLockIsReplaced(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	ctx := context.Background()
	cr := NewRepository(db, clock.System{})
	if locked, err := cr.AcquireLock(ctx); err != nil || !locked {
		t.Fatalf("first lock: locked=%v err=%v", locked, err)
	}
	if _, err := db.Exec(`UPDATE closure_lock SET locked_at = '2026-01-01T00:00:00Z'`); err != nil {
		t.Fatalf("age lock: %v", err)
	}
	if locked, err := cr.AcquireLock(ctx); err != nil || !locked {
		t.Fatalf("stale lock not replaced: locked=%v err=%v", locked, err)
	}
}

func TestRepository_PeriodStart_IgnoresDeletedBlocks(t *testing.T) {
	db := newTestDB(t)
	defer db.Close()

	insertWorkBlock(t, db, "2026-05-01", "2026-05-01T09:00:00Z", "2026-05-01T10:00:00Z")
	insertWorkBlock(t, db, "2026-06-10", "2026-06-10T09:00:00Z", "2026-06-10T10:00:00Z")
	if _, err := db.Exec(`UPDATE work_blocks SET status = 'deleted' WHERE work_date = '2026-05-01'`); err != nil {
		t.Fatalf("delete block: %v", err)
	}
	start, err := NewRepository(db, clock.System{}).PeriodStart(context.Background(), time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("period start: %v", err)
	}
	if got := start.Format("2006-01-02"); got != "2026-06-10" {
		t.Errorf("period start = %s, want 2026-06-10", got)
	}
}
