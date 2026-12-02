package occupancy

import (
	"strings"
	"testing"
	"time"
)

func awayEvents(rec *fakeRecorder) []recorded {
	var out []recorded
	for _, e := range rec.snapshot() {
		if e.event == AwayChangedEvent {
			out = append(out, e)
		}
	}
	return out
}

func waitAway(t *testing.T, rec *fakeRecorder, n int) []recorded {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if evs := awayEvents(rec); len(evs) >= n {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %d away events, got %+v", n, awayEvents(rec))
	return nil
}

// No activity after start: away after the delay. Activity: back to not away,
// and the timer restarts.
func TestAwayAfterQuietPeriod(t *testing.T) {
	svc, mc, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.awayAfter = 40 * time.Millisecond
	rec := &fakeRecorder{}
	svc.SetEventRecorder(rec)

	svc.startAway()
	evs := waitAway(t, rec, 1)
	if !strings.Contains(evs[0].data, `"away":true`) || !strings.Contains(evs[0].data, `"first":true`) || !svc.IsAway() {
		t.Fatalf("event = %+v", evs[0])
	}
	svc.occupied(CauseMobile, "seen mobile: x")
	evs = waitAway(t, rec, 2)
	if !strings.Contains(evs[1].data, `"away":false`) || !strings.Contains(evs[1].data, `"reason":"mobile"`) || svc.IsAway() {
		t.Fatalf("event = %+v", evs[1])
	}
	waitAway(t, rec, 3) // quiet again: away again
	if len(mc.Published(AwayTopic)) != 3 {
		t.Fatalf("published %d away messages", len(mc.Published(AwayTopic)))
	}
}

// Activity more often than the delay keeps the house not away, with one event.
func TestAwayResetByActivity(t *testing.T) {
	svc, _, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.awayAfter = 80 * time.Millisecond
	rec := &fakeRecorder{}
	svc.SetEventRecorder(rec)
	svc.startAway()
	for i := 0; i < 6; i++ {
		svc.occupied(CauseInput, "input change")
		time.Sleep(20 * time.Millisecond)
	}
	evs := awayEvents(rec)
	if len(evs) != 1 || !strings.Contains(evs[0].data, `"away":false`) {
		t.Fatalf("events = %+v", evs)
	}
}

// Owner rule (#916): with no phone configured, the house is never away.
func TestAwayNeverWithoutPhones(t *testing.T) {
	svc, mc, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.mobileDevices = nil
	svc.awayAfter = 10 * time.Millisecond
	svc.startAway()
	svc.occupied(CauseInput, "input change")
	time.Sleep(50 * time.Millisecond)
	if svc.IsAway() || len(mc.Published(AwayTopic)) != 0 {
		t.Fatal("away without any phone configured")
	}
}

func TestAwayDisabledWithZero(t *testing.T) {
	svc, mc, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.awayAfter = 0
	svc.startAway()
	svc.occupied(CauseInput, "input change")
	if len(mc.Published(AwayTopic)) != 0 {
		t.Fatal("away published while disabled")
	}
}
