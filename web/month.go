package web

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/smeir/zeitspur/internal/timeline"
)

type monthDay struct {
	Date          time.Time
	WorkedMinutes int
	OutsideMonth  bool
	Weekend       bool
	Today         bool
}

type monthWeek struct {
	Start         time.Time
	ISOYear       int
	ISOWeek       int
	Days          []monthDay
	WorkedMinutes int
	NeighborMonth time.Time
}

type monthView struct {
	Weeks        []monthWeek
	TotalMinutes int
	Workdays     int
	BookedDays   int
}

// monthGridBounds expands a month to complete Monday-to-Sunday weeks.
func monthGridBounds(month time.Time) (time.Time, time.Time) {
	first := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, month.Location())
	start, _ := weekBounds(first)
	_, end := weekBounds(first.AddDate(0, 1, -1))
	return start, end
}

// buildMonthView groups existing daily summaries without recalculating work time.
// month is the first of the month in UTC, so every grid day exists even where
// daylight saving skips local midnight. now is in the configured timezone.
func buildMonthView(month, now time.Time, summaries []*timeline.DaySummary) monthView {
	var view monthView
	start, end := monthGridBounds(month)
	byDate := make(map[string]*timeline.DaySummary, len(summaries))
	for _, summary := range summaries {
		byDate[summary.Date] = summary
	}
	for monday := start; !monday.After(end); monday = monday.AddDate(0, 0, 7) {
		year, number := monday.ISOWeek()
		week := monthWeek{Start: monday, ISOYear: year, ISOWeek: number}
		for i := 0; i < 7; i++ {
			date := monday.AddDate(0, 0, i)
			day := monthDay{
				Date:         date,
				OutsideMonth: date.Month() != month.Month(),
				Weekend:      i >= 5,
				Today:        sameDate(date, now),
			}
			booked := false
			if summary := byDate[date.Format("2006-01-02")]; summary != nil {
				day.WorkedMinutes, booked = summary.WorkedMinutes, summary.Booked
			}
			if day.OutsideMonth {
				week.NeighborMonth = date
			} else if day.WorkedMinutes > 0 {
				view.TotalMinutes += day.WorkedMinutes
				view.Workdays++
				if booked {
					view.BookedDays++
				}
			}
			week.WorkedMinutes += day.WorkedMinutes
			week.Days = append(week.Days, day)
		}
		view.Weeks = append(view.Weeks, week)
	}
	return view
}

func (s *Server) handleMonth(w http.ResponseWriter, r *http.Request) {
	now := s.clk.Now().In(s.location())
	date := dateFromQuery(r, now)
	month := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC)
	start, end := monthGridBounds(month)
	startStr, endStr := start.Format("2006-01-02"), end.Format("2006-01-02")
	days, err := timeline.NewService(s.db).Range(r.Context(), startStr, endStr)
	if err != nil {
		slog.Error("month timeline range failed", "error", err, "start", startStr, "end", endStr)
	}
	s.renderLayout(w, r, "month", map[string]any{
		"Title":          "PageMonth",
		"Nav":            "month",
		"Month":          month,
		"PrevMonth":      month.AddDate(0, -1, 0),
		"NextMonth":      month.AddDate(0, 1, 0),
		"IsCurrentMonth": now.Year() == month.Year() && now.Month() == month.Month(),
		"Calendar":       buildMonthView(month, now, days),
	}, http.StatusOK)
}
