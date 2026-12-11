package dayplan

import (
	"testing"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
)

// 2030-01-12 is a Saturday.
var saturday = time.Date(2030, 1, 12, 7, 30, 0, 0, time.UTC)

func set(dates ...string) map[string]bool {
	m := make(map[string]bool, len(dates))
	for _, d := range dates {
		m[d] = true
	}
	return m
}

func TestCompute(t *testing.T) {
	in := Inputs{
		Weekday:  DefaultWeekday,
		Away:     set("2030-01-14", "2030-01-15"),
		Rooms:    []string{"office", "kitchen"},
		Bookings: map[string]map[string]bool{"office": set("2030-01-14", "2030-01-16")},
	}
	days := Compute(saturday, in)
	if len(days) != PlanDays {
		t.Fatalf("got %d days, want %d", len(days), PlanDays)
	}

	type want struct {
		date, house, office, kitchen string
	}
	wants := []want{
		{"2030-01-12", "day-off", "day-off", "day-off"},
		{"2030-01-13", "day-off", "day-off", "day-off"},
		{"2030-01-14", "away", "away", "away"}, // away beats the booking
		{"2030-01-15", "away", "away", "away"},
		{"2030-01-16", "work-day", "home-office", "work-day"},
		{"2030-01-17", "work-day", "work-day", "work-day"},
		{"2030-01-18", "work-day", "work-day", "work-day"},
		{"2030-01-19", "day-off", "day-off", "day-off"},
	}
	for i, w := range wants {
		d := days[i]
		if d.Date != w.date || string(d.House.DayType) != w.house ||
			string(d.Rooms["office"].DayType) != w.office || string(d.Rooms["kitchen"].DayType) != w.kitchen {
			t.Errorf("day %d: got %s house=%s office=%s kitchen=%s, want %+v",
				i, d.Date, d.House.DayType, d.Rooms["office"].DayType, d.Rooms["kitchen"].DayType, w)
		}
	}
	if days[2].Rooms["office"].Source != myhome.DayPlanSourceAway {
		t.Errorf("office on an away day: source %s", days[2].Rooms["office"].Source)
	}
	if days[4].Rooms["office"].Source != myhome.DayPlanSourceBooking {
		t.Errorf("booked office: source %s", days[4].Rooms["office"].Source)
	}
	if days[4].House.Source != myhome.DayPlanSourceWeekday {
		t.Errorf("house on a booked day: source %s", days[4].House.Source)
	}
}

func TestCompute_NoRoomsNoCalendars(t *testing.T) {
	days := Compute(saturday, Inputs{Weekday: DefaultWeekday})
	for _, d := range days {
		if d.Rooms != nil {
			t.Errorf("%s: rooms %v, want none", d.Date, d.Rooms)
		}
		if d.House.Source != myhome.DayPlanSourceWeekday {
			t.Errorf("%s: source %s", d.Date, d.House.Source)
		}
	}
}

func TestCompute_StoredWeekdayDefault(t *testing.T) {
	// A stored default (Saturday as a work-day) wins over the built-in one.
	wd := func(w time.Weekday) myhome.DayType {
		if w == time.Saturday {
			return myhome.DayTypeWorkDay
		}
		return DefaultWeekday(w)
	}
	days := Compute(saturday, Inputs{Weekday: wd})
	if days[0].House.DayType != myhome.DayTypeWorkDay {
		t.Errorf("Saturday: %s, want work-day", days[0].House.DayType)
	}
}

func TestCompute_DSTWindow(t *testing.T) {
	// The window steps by calendar day, not by 24 h, across a DST change.
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	from := time.Date(2030, 3, 30, 23, 30, 0, 0, loc) // the night before the spring change
	days := Compute(from, Inputs{Weekday: DefaultWeekday})
	if days[0].Date != "2030-03-30" || days[1].Date != "2030-03-31" || days[2].Date != "2030-04-01" {
		t.Errorf("dates: %s %s %s", days[0].Date, days[1].Date, days[2].Date)
	}
}
