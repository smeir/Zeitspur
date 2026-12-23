package timeutil

import "testing"

func TestFormatHoursMinutes(t *testing.T) {
	for _, tt := range []struct {
		minutes int
		want    string
	}{
		{0, "0:00"},
		{5, "0:05"},
		{42, "0:42"},
		{60, "1:00"},
		{495, "8:15"},
		{2405, "40:05"},
		{10035, "167:15"},
		{-15, "0:15"},
	} {
		if got := FormatHoursMinutes(tt.minutes); got != tt.want {
			t.Errorf("FormatHoursMinutes(%d) = %q, want %q", tt.minutes, got, tt.want)
		}
	}
}

func TestFormatMinutes(t *testing.T) {
	tests := []struct {
		minutes int
		want    string
	}{
		{0, "0m"},
		{42, "42m"},
		{60, "1h 0m"},
		{90, "1h 30m"},
		{342, "5h 42m"},
		{632, "10h 32m"},
		{-15, "15m"},
	}

	for _, tt := range tests {
		if got := FormatMinutes(tt.minutes); got != tt.want {
			t.Errorf("FormatMinutes(%d) = %q, want %q", tt.minutes, got, tt.want)
		}
	}
}
