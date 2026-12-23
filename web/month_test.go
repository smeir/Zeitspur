package web

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/smeir/zeitspur/internal/timeline"
)

func TestMonthGrid(t *testing.T) {
	for _, tc := range []struct {
		name, month, first, last          string
		weeks, firstISOYear, firstISOWeek int
	}{
		{"six weeks", "2026-11-01", "2026-10-26", "2026-12-06", 6, 2026, 44},
		{"four weeks", "2027-02-01", "2027-02-01", "2027-02-28", 4, 2027, 5},
		{"leap year", "2024-02-01", "2024-01-29", "2024-03-03", 5, 2024, 5},
		{"ISO year boundary", "2021-01-01", "2020-12-28", "2021-01-31", 5, 2020, 53},
	} {
		t.Run(tc.name, func(t *testing.T) {
			month, err := time.Parse("2006-01-02", tc.month)
			if err != nil {
				t.Fatal(err)
			}
			start, end := monthGridBounds(month)
			if start.Format("2006-01-02") != tc.first || end.Format("2006-01-02") != tc.last {
				t.Fatalf("grid = %s to %s, want %s to %s", start, end, tc.first, tc.last)
			}
			view := buildMonthView(month, month, nil)
			if len(view.Weeks) != tc.weeks {
				t.Fatalf("weeks = %d, want %d", len(view.Weeks), tc.weeks)
			}
			first := view.Weeks[0]
			if first.ISOYear != tc.firstISOYear || first.ISOWeek != tc.firstISOWeek {
				t.Errorf("first ISO week = %d/%d, want %d/%d", first.ISOYear, first.ISOWeek, tc.firstISOYear, tc.firstISOWeek)
			}
			for i, week := range view.Weeks {
				if week.Start.Weekday() != time.Monday || len(week.Days) != 7 {
					t.Fatalf("week %d is not a full Monday-to-Sunday week: %+v", i, week)
				}
				for j, day := range week.Days {
					want := start.AddDate(0, 0, i*7+j)
					if !day.Date.Equal(want) || day.Date.Hour() != 0 {
						t.Errorf("day %d/%d = %s, want %s", i, j, day.Date, want)
					}
					if day.Weekend != (j >= 5) {
						t.Errorf("day %s: weekend = %v", day.Date, day.Weekend)
					}
					if day.OutsideMonth != (day.Date.Month() != month.Month()) {
						t.Errorf("day %s: incorrect neighboring-month flag", day.Date)
					}
				}
			}
		})
	}
}

func TestBuildMonthViewTotals(t *testing.T) {
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	view := buildMonthView(month, month.AddDate(0, 0, 10), []*timeline.DaySummary{
		{Date: "2026-10-26", WorkedMinutes: 60, Booked: true},
		{Date: "2026-10-30", WorkedMinutes: 90, Booked: true},
		{Date: "2026-11-01", WorkedMinutes: 15, Booked: true}, // Sunday also counts.
		{Date: "2026-11-02", WorkedMinutes: 480, Booked: true},
		{Date: "2026-11-11", WorkedMinutes: 465},
		{Date: "2026-11-20", Booked: true}, // Booking without work is not a workday.
		{Date: "2026-11-30", WorkedMinutes: 30},
		{Date: "2026-12-01", WorkedMinutes: 120, Booked: true},
		{Date: "2026-12-06", WorkedMinutes: 45, Booked: true},
	})
	if view.TotalMinutes != 990 || view.Workdays != 4 || view.BookedDays != 2 {
		t.Errorf("monthly totals = %d minutes, %d workdays, %d booked; want 990, 4, 2", view.TotalMinutes, view.Workdays, view.BookedDays)
	}
	var totals []int
	for _, week := range view.Weeks {
		totals = append(totals, week.WorkedMinutes)
	}
	if want := []int{165, 480, 465, 0, 0, 195}; !slices.Equal(totals, want) {
		t.Errorf("weekly totals = %v, want %v", totals, want)
	}
	if got := view.Weeks[0].NeighborMonth.Month(); got != time.October {
		t.Errorf("leading neighbor = %s, want October", got)
	}
	if !view.Weeks[1].NeighborMonth.IsZero() {
		t.Error("interior week should not have a neighboring month")
	}
	if got := view.Weeks[5].NeighborMonth.Month(); got != time.December {
		t.Errorf("trailing neighbor = %s, want December", got)
	}
	if !view.Weeks[2].Days[2].Today {
		t.Error("November 11 should be marked as today")
	}
}

func TestBuildMonthViewTodayUsesLocalDate(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 11, 1, 1, 30, 0, 0, time.UTC).In(loc)
	view := buildMonthView(month, now, nil)
	var marked []string
	for _, week := range view.Weeks {
		for _, day := range week.Days {
			if day.Today {
				marked = append(marked, day.Date.Format("2006-01-02"))
			}
		}
	}
	if !slices.Equal(marked, []string{"2026-10-31"}) {
		t.Errorf("today markers = %v, want only October 31 in New York", marked)
	}
}

func newMonthTestServer(t *testing.T, zone, language string, now time.Time) (*Server, *sql.DB) {
	t.Helper()
	srv, db := newBookingTestServer(t, now)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	cfg := srv.config()
	cfg.App.Timezone = zone
	cfg.App.Language = language
	srv.setConfig(cfg, cfg.Location())
	return srv, db
}

func monthResponse(t *testing.T, srv *Server, path string) string {
	t.Helper()
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("%s: expected 200, got %d: %s", path, rr.Code, rr.Body.String())
	}
	return rr.Body.String()
}

func TestServer_MonthCalendarAndTotals(t *testing.T) {
	srv, db := newMonthTestServer(t, "UTC", "de", time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC))
	for _, block := range []struct {
		date, status string
		minutes      int
	}{
		{"2026-10-25", "active", 600}, // Neither displayed nor counted.
		{"2026-10-26", "active", 60},
		{"2026-11-01", "active", 15},
		{"2026-11-02", "active", 480},
		{"2026-11-11", "ignored", 60},
		{"2026-11-12", "deleted", 60},
		{"2026-11-30", "active", 30},
		{"2026-12-01", "active", 120},
		{"2026-12-06", "active", 45},
		{"2026-12-07", "active", 600}, // Neither displayed nor counted.
	} {
		start, err := time.Parse(time.RFC3339, block.date+"T09:00:00Z")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(context.Background(), `
			INSERT INTO work_blocks (work_date, started_at, ended_at, source, status, created_at, updated_at)
			VALUES (?, ?, ?, 'manual', ?, ?, ?)
		`, block.date, start.Format(time.RFC3339Nano), start.Add(time.Duration(block.minutes)*time.Minute).Format(time.RFC3339Nano), block.status, start.Format(time.RFC3339Nano), start.Format(time.RFC3339Nano)); err != nil {
			t.Fatalf("insert block: %v", err)
		}
	}
	if _, err := db.ExecContext(context.Background(), `
		INSERT INTO day_status (work_date, booked, updated_at) VALUES (?, 1, ?), (?, 1, ?), (?, 1, ?)
	`, "2026-10-26", "2026-11-11T12:00:00Z", "2026-11-02", "2026-11-11T12:00:00Z", "2026-12-01", "2026-11-11T12:00:00Z"); err != nil {
		t.Fatalf("insert booking status: %v", err)
	}
	body := monthResponse(t, srv, "/month?date=2026-11-12")
	for _, want := range []string{
		"Monatsübersicht", "Nur November", "<strong>8:45</strong>", "3 Arbeitstage", "1 von 3 Arbeitstagen gebucht",
		`href="/month?date=2026-10-01"`, `href="/month?date=2026-12-01"`,
		`href="/day/2026-10-26"`, `href="/day/2026-12-06"`,
		`href="/week?date=2026-10-26" aria-label="KW 44 · 2026"`,
		`href="/week?date=2026-11-30" aria-label="KW 49 · 2026"`,
		`aria-current="date"`, "inkl. Okt", "inkl. Dez", "inklusive Randtage",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("month response missing %q", want)
		}
	}
	if got := strings.Count(body, `href="/day/`); got != 42 {
		t.Errorf("day links = %d, want 42", got)
	}
	if got := strings.Count(body, "month-day-outside"); got != 12 {
		t.Errorf("neighboring-month days = %d, want 12", got)
	}
	for _, unwanted := range []string{`class="bar"`, `class="booked"`, "booked-check", `href="/day/2026-10-25"`, `href="/day/2026-12-07"`, "ZgotmplZ", "<no value>"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("month response unexpectedly contains %q", unwanted)
		}
	}
	totals := regexp.MustCompile(`<td class="month-week-total">\s*<strong>([^<]+)`).FindAllStringSubmatch(body, -1)
	var values []string
	for _, total := range totals {
		values = append(values, strings.TrimSpace(total[1]))
	}
	if want := []string{"1:15", "8:00", "–", "–", "–", "3:15"}; !slices.Equal(values, want) {
		t.Errorf("rendered weekly totals = %v, want %v", values, want)
	}
}

// Daylight saving skips local midnight on these days, so deriving a cell from
// local midnight would repeat the previous day.
func TestServer_MonthDaylightSavingDays(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ zone, date, heading string }{
		{"Europe/Berlin", "2026-03-29", "March 2026"},
		{"Europe/Berlin", "2026-10-25", "October 2026"},
		{"America/New_York", "2026-03-08", "March 2026"},
		{"America/Sao_Paulo", "2018-11-04", "November 2018"},
		{"America/Asuncion", "2023-10-01", "October 2023"},
	} {
		srv, _ := newMonthTestServer(t, tc.zone, "en", now)
		body := monthResponse(t, srv, "/month?date="+tc.date)
		if !strings.Contains(body, `<h2 id="month-title">`+tc.heading+`</h2>`) {
			t.Errorf("%s %s: missing heading %q", tc.zone, tc.date, tc.heading)
		}
		links := regexp.MustCompile(`href="/day/[^"]+"`).FindAllString(body, -1)
		if unique := slices.Compact(slices.Sorted(slices.Values(links))); len(links) == 0 || len(unique) != len(links) {
			t.Errorf("%s %s: %d day links, %d unique", tc.zone, tc.date, len(links), len(unique))
		}
		if !slices.Contains(links, `href="/day/`+tc.date+`"`) {
			t.Errorf("%s: missing day %s", tc.zone, tc.date)
		}
	}
}

func TestServer_MonthLocalizationAndNavigation(t *testing.T) {
	now := time.Date(2026, 11, 1, 1, 30, 0, 0, time.UTC) // Still October 31 in New York.
	srv, _ := newMonthTestServer(t, "America/New_York", "en", now)
	for _, path := range []string{"/month", "/month?date=invalid"} {
		body := monthResponse(t, srv, path)
		for _, want := range []string{"October 2026", "October only", ">Mon</th>", ">Sun</th>", `href="/day/2026-10-31"`, `aria-current="date"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", path, want)
			}
		}
		if strings.Contains(body, `class="btn btn-ghost btn-sm month-current-link"`) {
			t.Errorf("%s: should not show a jump link on the current month", path)
		}
	}
	body := monthResponse(t, srv, "/month?date=2026-11-01")
	for _, want := range []string{"November 2026", "Monthly overview", "November only", "0 of 0 workdays booked", `class="btn btn-ghost btn-sm month-current-link" href="/month"`, `aria-label="Week 44 · 2026"`, "incl. Oct", "incl. Dec"} {
		if !strings.Contains(body, want) {
			t.Errorf("English November response missing %q", want)
		}
	}
	if strings.Contains(body, "Monatsübersicht") || strings.Contains(body, "KW ") {
		t.Error("English month response contains German labels")
	}
	body = monthResponse(t, srv, "/month?date=2021-01-01")
	if !strings.Contains(body, `aria-label="Week 53 · 2020"`) {
		t.Error("January 2021 should label the leading ISO week as belonging to 2020")
	}
}
