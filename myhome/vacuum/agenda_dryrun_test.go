package vacuum

import (
	"encoding/json"
	"testing"

	"github.com/asnowfix/home-automation/pkg/roomba"
)

func dryRunEvents(rec *fakeRecorder) []recordedEvent {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []recordedEvent
	for _, e := range rec.events {
		if e.event == AgendaWouldStartEvent || e.event == AgendaBackEvent {
			out = append(out, e)
		}
	}
	return out
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Docked, bin in and empty: the house empties, the agenda would start; it
// fills again, no mission: nothing to dock. Repeated signals are not edges.
func TestAgendaDryRunWouldStart(t *testing.T) {
	h, c := cleanHarness(t, robotVer, nil)
	c.onChange(with(docked(robotVer), func(s *roomba.Status) { s.BinPresent = true }))
	rec := &fakeRecorder{}
	h.svc.SetEventRecorder(rec)

	h.svc.Away(true, "timeout")
	h.svc.Away(true, "timeout")
	h.svc.Away(false, "mobile")
	evs := dryRunEvents(rec)
	if len(evs) != 2 || evs[0].event != AgendaWouldStartEvent || evs[1].event != AgendaBackEvent {
		t.Fatalf("events = %+v", evs)
	}
	if b := decode(t, evs[1].data); b["mission_running"] != false || b["would_dock"] != false {
		t.Fatalf("back = %v", b)
	}
	d := decode(t, evs[0].data)
	if d["ready"] != true || d["first"] != true || d["reason"] != "timeout" {
		t.Fatalf("data = %v", d)
	}
	if len(c.cleans) != 0 || len(c.commands) != 0 {
		t.Fatal("the dry run sent a command")
	}
}

func TestAgendaDryRunBlockedByFullBin(t *testing.T) {
	h, c := cleanHarness(t, robotVer, nil)
	c.onChange(with(docked(robotVer), func(s *roomba.Status) { s.BinPresent, s.BinFull = true, true }))
	rec := &fakeRecorder{}
	h.svc.SetEventRecorder(rec)
	h.svc.Away(true, "timeout")
	evs := dryRunEvents(rec)
	if len(evs) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	d := decode(t, evs[0].data)
	if d["ready"] != false || len(d["blocked_by"].([]any)) != 1 || d["blocked_by"].([]any)[0] != "bin_full" {
		t.Fatalf("data = %v", d)
	}
}

// Somebody comes back during a mission started by hand: the agenda must not
// interrupt it.
func TestAgendaDryRunBackKeepsManualMission(t *testing.T) {
	h, c := cleanHarness(t, robotVer, nil)
	rec := &fakeRecorder{}
	h.svc.SetEventRecorder(rec)
	h.svc.Away(true, "timeout")
	c.onChange(with(running(docked(robotVer)), func(s *roomba.Status) { s.BinPresent, s.Initiator = true, "rmtApp" }))
	h.svc.Away(false, "mobile")
	evs := dryRunEvents(rec)
	if len(evs) != 2 || evs[1].event != AgendaBackEvent {
		t.Fatalf("events = %+v", evs)
	}
	b := decode(t, evs[1].data)
	if b["mission_running"] != true || b["would_dock"] != false || b["initiator"] != InitiatorApp {
		t.Fatalf("back = %v", b)
	}
	if len(c.commands) != 0 {
		t.Fatal("the dry run sent a command")
	}
}

// Somebody comes back during an agenda mission: the agenda would dock it.
func TestAgendaDryRunBackDocksAgendaMission(t *testing.T) {
	h, c := cleanHarness(t, robotVer, nil)
	rec := &fakeRecorder{}
	h.svc.SetEventRecorder(rec)
	c.onChange(with(running(docked(robotVer)), func(s *roomba.Status) { s.BinPresent = true }))
	h.svc.mu.Lock()
	for _, r := range h.svc.robots {
		r.missions.open.initiator = InitiatorAgenda // as #919 will set it
	}
	h.svc.mu.Unlock()
	h.svc.Away(false, "input")
	evs := dryRunEvents(rec)
	if len(evs) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if b := decode(t, evs[0].data); b["would_dock"] != true || b["initiator"] != InitiatorAgenda {
		t.Fatalf("back = %v", b)
	}
	if len(c.commands) != 0 {
		t.Fatal("the dry run sent a command")
	}
}
