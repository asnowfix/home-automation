package myhome

import "time"

// Day plan (#946): the day type of the house and of each room, for today and
// the next days, computed by the daemon from an optional house away calendar,
// the room booking calendars and the weekday defaults. Published retained on
// DayPlanTopic and returned by the dayplan.get RPC verb.

// DayPlanTopic is the retained MQTT topic carrying the current DayPlan (JSON).
const DayPlanTopic = "myhome/dayplan"

// The day plan produces DayTypeAway (house away calendar: the whole house,
// every room) and DayTypeHomeOffice (room booking calendar: that room only), in
// addition to the weekday defaults DayTypeWorkDay and DayTypeDayOff. All four
// are defined with DayType in temperature.go.

// DayPlanSource says which input decided a day type.
type DayPlanSource string

const (
	DayPlanSourceAway    DayPlanSource = "away-calendar"
	DayPlanSourceBooking DayPlanSource = "booking-calendar"
	DayPlanSourceWeekday DayPlanSource = "weekday-default"
)

// DayPlanEntry is one day type with the input that decided it.
type DayPlanEntry struct {
	DayType DayType       `json:"day_type"`
	Source  DayPlanSource `json:"source"`
}

// DayPlanDay is the plan of one date (local time, "2006-01-02").
type DayPlanDay struct {
	Date  string                  `json:"date"`
	House DayPlanEntry            `json:"house"`
	Rooms map[string]DayPlanEntry `json:"rooms,omitempty"`
}

// DayPlanCalendarStatus describes one calendar input, without its URL (a secret).
type DayPlanCalendarStatus struct {
	// OK is true when the last fetch succeeded.
	OK bool `json:"ok"`
	// LastSuccess is when the dates in use were fetched; zero if never.
	LastSuccess time.Time `json:"last_success,omitzero"`
	// Error is the last fetch error, if the last fetch failed.
	Error string `json:"error,omitempty"`
}

// DayPlan is the document published on DayPlanTopic and returned by dayplan.get.
type DayPlan struct {
	GeneratedAt time.Time    `json:"generated_at"`
	Days        []DayPlanDay `json:"days"` // today first, then the next days
	// AwayCalendar is nil when no house away calendar is configured.
	AwayCalendar *DayPlanCalendarStatus `json:"away_calendar,omitempty"`
	// RoomCalendars lists the rooms that have a booking calendar.
	RoomCalendars map[string]DayPlanCalendarStatus `json:"room_calendars,omitempty"`
}
