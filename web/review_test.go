package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/smeir/zeitspur/internal/copilot"
)

// newRequest builds a request addressed to the test server's loopback address.
// httptest defaults to example.com, which the host check rejects.
func newRequest(method, target string, body *strings.Reader) *http.Request {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, body)
	}
	req.Host = "127.0.0.1:8787"
	return req
}

func getPage(t *testing.T, srv *Server, path string) string {
	t.Helper()
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, newRequest(http.MethodGet, path, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s: expected 200, got %d", path, rr.Code)
	}
	return rr.Body.String()
}

func postForm(t *testing.T, srv *Server, path string, form url.Values) int {
	t.Helper()
	token := fetchCSRToken(t, srv)
	form.Set("csrf_token", token)
	req := newRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr.Code
}

// TestServer_RejectsForeignHost covers DNS rebinding: a foreign site that
// resolves to 127.0.0.1 is same-origin for the browser, so neither the CSRF
// cookie nor SameSite stops it.
func TestServer_RejectsForeignHost(t *testing.T) {
	srv, _ := newTestServer(t)
	for host, want := range map[string]int{
		"127.0.0.1:8787":       http.StatusOK,
		"localhost:8787":       http.StatusOK,
		"[::1]:8787":           http.StatusOK,
		"zeitspur.localhost":   http.StatusOK,
		"attacker.example":     http.StatusForbidden,
		"attacker.example:80":  http.StatusForbidden,
		"127.0.0.1.nip.io":     http.StatusForbidden,
		"localhost.attacker.x": http.StatusForbidden,
		"":                     http.StatusForbidden,
	} {
		req := newRequest(http.MethodGet, "/week", nil)
		req.Host = host
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Errorf("host %q: got %d, want %d", host, rr.Code, want)
		}
	}

	// A deliberately exposed server is reachable under names we cannot know.
	cfg := srv.config()
	cfg.Server.ListenAddress = "0.0.0.0:8787"
	srv.setConfig(cfg, srv.location())
	req := newRequest(http.MethodGet, "/week", nil)
	req.Host = "workstation:8787"
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("exposed server: got %d, want 200", rr.Code)
	}
}

func TestServer_UnknownClosureReturns404(t *testing.T) {
	srv, _ := newTestServer(t)
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, newRequest(http.MethodGet, "/closures/999", nil))
	if rr.Code != http.StatusNotFound {
		t.Errorf("got %d, want 404", rr.Code)
	}
}

// TestServer_IgnoreRunningBlockAfterRebuild covers the running block: every
// poll gives it a new ID and a new end, so a page is outdated within seconds.
func TestServer_IgnoreRunningBlockAfterRebuild(t *testing.T) {
	srv, db := newTestServer(t)
	if _, err := db.Exec(`
		INSERT INTO work_blocks (id, work_date, started_at, ended_at, source, status, created_at, updated_at)
		VALUES (7, '2026-06-13', '2026-06-13T09:00:00.5Z', '2026-06-13T10:00:05Z', 'detected', 'active', '2026-06-13T09:00:00Z', '2026-06-13T09:00:00Z')
	`); err != nil {
		t.Fatalf("insert block: %v", err)
	}
	code := postForm(t, srv, "/day/2026-06-13/block/6/ignore", url.Values{
		"started_at": {"2026-06-13T09:00:00.5Z"},
		"ended_at":   {"2026-06-13T10:00:00Z"},
	})
	if code != http.StatusFound {
		t.Fatalf("got %d, want 302", code)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM work_blocks WHERE id = 7`).Scan(&status); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status != "ignored" {
		t.Errorf("status = %s, want ignored", status)
	}
}

func TestServer_StaleUnignoreKeepsDeletedBlock(t *testing.T) {
	srv, db := newTestServer(t)
	if _, err := db.Exec(`
		INSERT INTO work_blocks (id, work_date, started_at, ended_at, source, status, created_at, updated_at)
		VALUES (1, '2026-06-13', '2026-06-13T09:00:00Z', '2026-06-13T10:00:00Z', 'manual', 'deleted', '2026-06-13T09:00:00Z', '2026-06-13T09:00:00Z')
	`); err != nil {
		t.Fatalf("insert block: %v", err)
	}
	postForm(t, srv, "/day/2026-06-13/block/1/unignore", url.Values{})
	var status string
	if err := db.QueryRow(`SELECT status FROM work_blocks WHERE id = 1`).Scan(&status); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status != "deleted" {
		t.Errorf("status = %s, want deleted", status)
	}
}

func TestServer_WriteErrorsReturn500(t *testing.T) {
	block := url.Values{"start_hour": {"09"}, "start_minute": {"00"}, "end_hour": {"10"}, "end_minute": {"00"}}
	for path, form := range map[string]url.Values{
		"/day/2026-06-13/block":            block,
		"/day/2026-06-13/block/1/ignore":   {},
		"/day/2026-06-13/block/1/unignore": {},
		"/booking/bulk":                    {"dates": {"2026-06-13"}, "booked": {"true"}},
	} {
		srv, db := newTestServer(t)
		for _, table := range []string{"work_blocks", "day_status"} {
			if _, err := db.Exec(`DROP TABLE ` + table); err != nil {
				t.Fatalf("drop %s: %v", table, err)
			}
		}
		if code := postForm(t, srv, path, form); code != http.StatusInternalServerError {
			t.Errorf("%s: got %d, want 500", path, code)
		}
	}
}

func TestServer_BulkBookingRejectsInvalidDate(t *testing.T) {
	srv, db := newTestServer(t)
	form := url.Values{"dates": {"2026-06-13", "2026-6-1x"}, "booked": {"true"}}
	if code := postForm(t, srv, "/booking/bulk", form); code != http.StatusBadRequest {
		t.Errorf("got %d, want 400", code)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM day_status`).Scan(&rows); err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows != 0 {
		t.Errorf("stored %d rows from a rejected request", rows)
	}
}

func TestServer_SettingsKeepUnlistedTimezone(t *testing.T) {
	srv, _ := newTestServer(t)
	cfg := srv.config()
	cfg.App.Timezone = "Europe/Vienna"
	srv.setConfig(cfg, cfg.Location())
	if body := getPage(t, srv, "/settings"); !strings.Contains(body, `<option value="Europe/Vienna" selected>`) {
		t.Error("configured timezone is not selectable, saving would reset it")
	}
}

func TestServer_ClosureTimesUseConfiguredTimezone(t *testing.T) {
	srv, db := newTestServer(t)
	cfg := srv.config()
	cfg.App.Timezone = "Europe/Berlin"
	srv.setConfig(cfg, cfg.Location())
	if _, err := db.Exec(`
		INSERT INTO booking_closures
			(period_start, period_end, booking_day, closed_at, tracked_workday_count, booked_workday_count, unbooked_workday_count, tracked_minutes_snapshot)
		VALUES ('2026-06-12', '2026-06-13', '2026-06-13', '2026-06-13T17:00:00Z', 1, 1, 0, 60)
	`); err != nil {
		t.Fatalf("insert closure: %v", err)
	}
	for _, path := range []string{"/closures", "/closures/1"} {
		if body := getPage(t, srv, path); !strings.Contains(body, "13.06.2026 19:00") {
			t.Errorf("%s does not show the local closing time", path)
		}
	}
}

func TestServer_NextFetchFollowsLastSnapshot(t *testing.T) {
	now := time.Date(2026, 6, 18, 8, 40, 0, 0, time.UTC)
	srv, db := newBookingTestServer(t, now)
	cfg := srv.config()
	cfg.Copilot.Enabled = true
	cfg.Copilot.FetchInterval = "1h"
	srv.setConfig(cfg, time.UTC)
	if err := copilot.NewRepository(db).Store(context.Background(), &copilot.Snapshot{
		FetchedAt: now.Add(-30 * time.Minute), OK: true, EntitlementCredits: 100, RemainingCredits: 50, UsedCredits: 50, PercentRemaining: 50,
	}); err != nil {
		t.Fatalf("store: %v", err)
	}
	if body := getPage(t, srv, "/copilot"); !strings.Contains(body, "18.06.2026 09:10") {
		t.Error("next fetch is not last fetch + interval")
	}
	cfg.Copilot.Enabled = false
	srv.setConfig(cfg, time.UTC)
	if body := getPage(t, srv, "/copilot"); strings.Contains(body, "18.06.2026 09") {
		t.Error("disabled tracking still announces a next fetch")
	}
}

func TestServer_AsideDaysRemainingUsesCalendarDays(t *testing.T) {
	for _, tt := range []struct{ timezone, bookingDay, want string }{
		{"Europe/Berlin", "2026-06-17", "-1 Tage"},
		{"America/New_York", "2026-06-19", "1 Tage"},
	} {
		srv, db := newBookingTestServer(t, time.Date(2026, 6, 18, 15, 0, 0, 0, time.UTC))
		cfg := srv.config()
		cfg.App.Timezone = tt.timezone
		srv.setConfig(cfg, cfg.Location())
		if _, err := db.Exec(`INSERT INTO booking_settings (id, current_booking_day, updated_at) VALUES (1, ?, '2026-06-01T00:00:00Z')`, tt.bookingDay); err != nil {
			t.Fatalf("insert booking day: %v", err)
		}
		if body := getPage(t, srv, "/day/2026-06-18"); !strings.Contains(body, `<span class="v warn">`+tt.want+`</span>`) {
			t.Errorf("%s: aside does not show %q", tt.timezone, tt.want)
		}
	}
}

func TestServer_ClosePreviewIsFullPage(t *testing.T) {
	srv, db := newBookingTestServer(t, time.Date(2026, 6, 18, 8, 0, 0, 0, time.UTC))
	if _, err := db.Exec(`
		INSERT INTO booking_settings (id, current_booking_day, updated_at) VALUES (1, '2026-06-17', '2026-06-01T00:00:00Z');
		INSERT INTO day_status (work_date, booked, updated_at) VALUES ('2026-06-17', 1, '2026-06-17T00:00:00Z');
	`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	body := getPage(t, srv, "/booking/close-preview")
	if !strings.Contains(body, "/static/style.css") {
		t.Error("preview is rendered without layout")
	}
	if strings.Contains(body, `name="confirm"`) {
		t.Error("preview asks to acknowledge unbooked days although all are booked")
	}
}

// TestServer_RunningBlockSinceYesterday checks the timeline of a block that
// crossed midnight, and that an ignored running block is not drawn as running.
func TestServer_RunningBlockSinceYesterday(t *testing.T) {
	srv, db := newBookingTestServer(t, time.Date(2026, 6, 18, 2, 0, 0, 0, time.UTC))
	if _, err := db.Exec(`
		INSERT INTO activity_events (occurred_at, event_type, provider, created_at)
		VALUES ('2026-06-17T22:00:00Z', 'active', 'mock', '2026-06-17T22:00:00Z');
		INSERT INTO work_blocks (work_date, started_at, ended_at, source, status, created_at, updated_at)
		VALUES ('2026-06-18', '2026-06-18T00:00:00Z', '2026-06-18T01:59:55Z', 'detected', 'active', '2026-06-18T00:00:00Z', '2026-06-18T00:00:00Z');
	`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	body := getPage(t, srv, "/day/2026-06-18")
	if got := strings.Count(body, `class="tl-block `); got != 1 {
		t.Errorf("got %d timeline blocks, want 1", got)
	}
	if !strings.Contains(body, `<div class="tl-block run" style="left: 0.00%; width: 8.33%;">2h 0m</div>`) {
		t.Error("running block does not start at midnight")
	}

	if _, err := db.Exec(`UPDATE work_blocks SET status = 'ignored'`); err != nil {
		t.Fatalf("ignore: %v", err)
	}
	if body := getPage(t, srv, "/day/2026-06-18"); strings.Contains(body, `class="tl-block run"`) {
		t.Error("ignored running block is still drawn")
	}
}
