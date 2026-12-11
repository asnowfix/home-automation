package dayplan

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/go-logr/logr"
	"github.com/jmoiron/sqlx"
	_ "modernc.org/sqlite"
)

// calendarServer serves the fixtures under made-up secret paths; fail makes
// every request answer 500, as an unreachable calendar would.
type calendarServer struct {
	*httptest.Server
	fail atomic.Bool
}

func newCalendarServer(t *testing.T) *calendarServer {
	t.Helper()
	cs := &calendarServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cs.fail.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		body, err := os.ReadFile(filepath.Join("testdata", filepath.Base(r.URL.Path)))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func openDB(t *testing.T, path string) *sqlx.DB {
	t.Helper()
	db, err := sqlx.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func newService(t *testing.T, db *sqlx.DB, mc mqtt.Client, awayURL string, rooms map[string]string) *Service {
	t.Helper()
	s, err := New(logr.Discard(), mc, db, Config{AwayICalURL: awayURL, FetchTimeout: 2 * time.Second}, nil,
		func() (map[string]string, error) { return rooms, nil })
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.now = func() time.Time { return saturday }
	return s
}

// dayTypes flattens a plan to "house/office" per day for compact comparison.
func dayTypes(p *myhome.DayPlan) []string {
	out := make([]string, 0, len(p.Days))
	for _, d := range p.Days {
		out = append(out, string(d.House.DayType)+"/"+string(d.Rooms["office"].DayType))
	}
	return out
}

// Away 14..16 (multi-day), office booked 14 (overlaps away) and 17, a timed
// slot on 18 that is not a day booking.
var wantOverlap = []string{
	"day-off/day-off",      // Sat 12
	"day-off/day-off",      // Sun 13
	"away/away",            // Mon 14: away beats the booking
	"away/away",            // Tue 15
	"away/away",            // Wed 16
	"work-day/home-office", // Thu 17: booked
	"work-day/work-day",    // Fri 18: timed slot only
	"day-off/day-off",      // Sat 19
}

func TestService_OverlapAndPublish(t *testing.T) {
	cs := newCalendarServer(t)
	mc := mqtt.NewRecordingMockClient()
	s := newService(t, openDB(t, ":memory:"), mc, cs.URL+"/secret-a/away-multiday.ics",
		map[string]string{"office": cs.URL + "/secret-b/office-booking.ics", "kitchen": ""})

	p := s.Refresh(context.Background())
	if got := dayTypes(p); strings.Join(got, ",") != strings.Join(wantOverlap, ",") {
		t.Errorf("plan:\n got %v\nwant %v", got, wantOverlap)
	}
	if p.AwayCalendar == nil || !p.AwayCalendar.OK {
		t.Errorf("away calendar status: %+v", p.AwayCalendar)
	}
	if _, ok := p.RoomCalendars["kitchen"]; ok {
		t.Error("kitchen has no calendar but is listed in room_calendars")
	}
	if p.Days[5].Rooms["kitchen"].DayType != myhome.DayTypeWorkDay {
		t.Errorf("kitchen on the office's booked day: %s", p.Days[5].Rooms["kitchen"].DayType)
	}

	msgs := mc.Published(myhome.DayPlanTopic)
	if len(msgs) != 1 {
		t.Fatalf("published %d messages on %s, want 1", len(msgs), myhome.DayPlanTopic)
	}
	if strings.Contains(string(msgs[0]), "secret-") {
		t.Error("published plan leaks a calendar URL")
	}
	var decoded myhome.DayPlan
	if err := json.Unmarshal(msgs[0], &decoded); err != nil {
		t.Fatalf("published plan is not JSON: %v", err)
	}
	if len(decoded.Days) != PlanDays {
		t.Errorf("published %d days", len(decoded.Days))
	}
	if s.Plan() != p {
		t.Error("Plan() does not return the last plan")
	}
}

func TestService_FetchFailureKeepsLastPlan(t *testing.T) {
	cs := newCalendarServer(t)
	mc := mqtt.NewRecordingMockClient()
	s := newService(t, openDB(t, ":memory:"), mc, cs.URL+"/secret-a/away-multiday.ics",
		map[string]string{"office": cs.URL + "/secret-b/office-booking.ics"})

	s.Refresh(context.Background())
	cs.fail.Store(true)
	p := s.Refresh(context.Background())

	if got := dayTypes(p); strings.Join(got, ",") != strings.Join(wantOverlap, ",") {
		t.Errorf("plan after a failed fetch:\n got %v\nwant %v", got, wantOverlap)
	}
	if p.AwayCalendar.OK || p.AwayCalendar.Error == "" || p.AwayCalendar.LastSuccess.IsZero() {
		t.Errorf("away calendar status after failure: %+v", p.AwayCalendar)
	}
	if st := p.RoomCalendars["office"]; st.OK || st.Error == "" {
		t.Errorf("office calendar status after failure: %+v", st)
	}
	if strings.Contains(p.AwayCalendar.Error, "secret-") {
		t.Errorf("error leaks the URL: %s", p.AwayCalendar.Error)
	}
}

func TestService_RestartKeepsLastPlanFromDB(t *testing.T) {
	cs := newCalendarServer(t)
	dbPath := filepath.Join(t.TempDir(), "myhome.db")
	away := cs.URL + "/secret-a/away-multiday.ics"
	rooms := map[string]string{"office": cs.URL + "/secret-b/office-booking.ics"}

	first := newService(t, openDB(t, dbPath), mqtt.NewRecordingMockClient(), away, rooms)
	first.Refresh(context.Background())

	// The daemon restarts while the internet is down.
	cs.fail.Store(true)
	second := newService(t, openDB(t, dbPath), mqtt.NewRecordingMockClient(), away, rooms)
	p := second.Refresh(context.Background())
	if got := dayTypes(p); strings.Join(got, ",") != strings.Join(wantOverlap, ",") {
		t.Errorf("plan after restart without internet:\n got %v\nwant %v", got, wantOverlap)
	}

	// A changed URL is another calendar: its cached dates no longer apply.
	third := newService(t, openDB(t, dbPath), mqtt.NewRecordingMockClient(), cs.URL+"/secret-c/away-multiday.ics", nil)
	p = third.Refresh(context.Background())
	if p.Days[2].House.DayType != myhome.DayTypeWorkDay {
		t.Errorf("new away URL never fetched: Monday is %s, want work-day", p.Days[2].House.DayType)
	}
}

func TestService_NeverFetchedFallsBackToWeekday(t *testing.T) {
	cs := newCalendarServer(t)
	cs.fail.Store(true)
	s := newService(t, openDB(t, ":memory:"), mqtt.NewRecordingMockClient(), cs.URL+"/secret-a/away-multiday.ics",
		map[string]string{"office": cs.URL + "/secret-b/office-booking.ics"})
	p := s.Refresh(context.Background())
	for _, d := range p.Days {
		if d.House.Source != myhome.DayPlanSourceWeekday || d.Rooms["office"].Source != myhome.DayPlanSourceWeekday {
			t.Errorf("%s: house %+v office %+v, want weekday defaults", d.Date, d.House, d.Rooms["office"])
		}
	}
	if p.AwayCalendar == nil || p.AwayCalendar.OK || !p.AwayCalendar.LastSuccess.IsZero() {
		t.Errorf("away calendar status: %+v", p.AwayCalendar)
	}
}

func TestService_NoAwayCalendarConfigured(t *testing.T) {
	s := newService(t, openDB(t, ":memory:"), mqtt.NewRecordingMockClient(), "", nil)
	p := s.Refresh(context.Background())
	if p.AwayCalendar != nil {
		t.Errorf("away calendar status without a calendar: %+v", p.AwayCalendar)
	}
	if len(p.Days) != PlanDays || p.Days[0].House.DayType != myhome.DayTypeDayOff {
		t.Errorf("plan: %+v", p.Days)
	}
}
