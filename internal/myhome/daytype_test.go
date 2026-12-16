package myhome

import "testing"

func TestDayTypeValid(t *testing.T) {
	for _, dt := range []DayType{"work-day", "day-off", "away", "home-office"} {
		if !dt.Valid() {
			t.Errorf("%q should be valid", dt)
		}
	}
	for _, dt := range []DayType{"", "holiday", "Away", "work_day"} {
		if dt.Valid() {
			t.Errorf("%q should be invalid", dt)
		}
	}
	if got := DayTypeNames(); got != "work-day, day-off, away, home-office" {
		t.Errorf("DayTypeNames() = %q", got)
	}
}
