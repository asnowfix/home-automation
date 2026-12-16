package occupancy

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/sfr"
)

type recorded struct{ device, component, event, data string }

type fakeRecorder struct {
	mu     sync.Mutex
	events []recorded
}

func (f *fakeRecorder) RecordEvent(_ context.Context, device, component, event, _ string, data string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, recorded{device, component, event, data})
	return nil
}

func (f *fakeRecorder) snapshot() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.events...)
}

func waitEvents(t *testing.T, rec *fakeRecorder, n int) []recorded {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if evs := rec.snapshot(); len(evs) >= n {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %d events, got %+v", n, rec.snapshot())
	return nil
}

// One event per transition: repeated sightings while occupied record nothing,
// the window's expiry records occupied=false, the next sighting occupied=true.
func TestOccupancyChangedOnTransitionsOnly(t *testing.T) {
	svc, _, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.lastSeenWindow = 50 * time.Millisecond
	rec := &fakeRecorder{}
	svc.SetEventRecorder(rec)

	svc.occupied(CauseInput, "input change: x")
	svc.occupied(CauseInput, "input change: y")
	svc.occupied(CauseMobile, "seen mobile: z")
	evs := waitEvents(t, rec, 2) // first=true, then the timeout
	svc.occupied(CauseMobile, "seen mobile: z")
	evs = waitEvents(t, rec, 3)
	time.Sleep(20 * time.Millisecond) // well inside the window: no more events
	if got := rec.snapshot(); len(got) != 3 {
		t.Fatalf("events = %+v", got)
	}

	want := []string{
		`{"first":true,"occupied":true,"reason":"input"}`,
		`{"occupied":false,"reason":"timeout"}`,
		`{"occupied":true,"reason":"mobile"}`,
	}
	for i, e := range evs[:3] {
		if e.event != ChangedEvent || e.device != "house" || e.component != "occupancy" || e.data != want[i] {
			t.Errorf("event %d = %+v, want data %s", i, e, want[i])
		}
	}
}

// A phone sighting is recorded without the phone's name or address.
func TestOccupancyChangedHidesThePhone(t *testing.T) {
	checker := &fakeLanChecker{hosts: []*sfr.LanHost{{Name: "Someones-iPhone", Mac: "02:00:00:00:00:01", Status: "online"}}}
	svc, _, cancel := newTestService(t, checker)
	defer cancel()
	rec := &fakeRecorder{}
	svc.SetEventRecorder(rec)

	svc.checkMobilePresence()
	evs := waitEvents(t, rec, 1)
	if strings.Contains(evs[0].data, "iPhone") || strings.Contains(evs[0].data, "02:00") || !strings.Contains(evs[0].data, `"reason":"mobile"`) {
		t.Fatalf("data = %s", evs[0].data)
	}
}

// Without a recorder nothing breaks.
func TestOccupancyChangedWithoutRecorder(t *testing.T) {
	svc, _, cancel := newTestService(t, &fakeLanChecker{})
	defer cancel()
	svc.occupied(CauseInput, "input change: x")
}
