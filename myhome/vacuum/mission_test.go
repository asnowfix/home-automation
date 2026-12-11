package vacuum

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/roomba"
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// step is one state push, at an offset from t0.
type step struct {
	at time.Duration
	st roomba.Status
}

func base() roomba.Status {
	return roomba.Status{Name: "Edmond", Phase: roomba.PhaseCharge, Cycle: "none", Mission: 100, BinPresent: true}
}

func with(st roomba.Status, f func(*roomba.Status)) roomba.Status { f(&st); return st }

// play feeds the steps to a fresh tracker and returns every event produced.
func play(tr *missionTracker, steps ...step) []trackedEvent {
	var out []trackedEvent
	for _, s := range steps {
		out = append(out, tr.observe(s.st, t0.Add(s.at))...)
	}
	return out
}

func names(evs []trackedEvent) string {
	n := make([]string, len(evs))
	for i, e := range evs {
		n[i] = e.name
	}
	return strings.Join(n, ",")
}

func find(t *testing.T, evs []trackedEvent, name string) map[string]any {
	t.Helper()
	for _, e := range evs {
		if e.name == name {
			return e.data
		}
	}
	t.Fatalf("no %s in %s", name, names(evs))
	return nil
}

func TestMissionRoomCleanCompletes(t *testing.T) {
	d := base()
	tr := &missionTracker{startSent: t0.Add(-5 * time.Second)}
	start := with(d, func(s *roomba.Status) {
		s.Phase, s.Cycle, s.Mission, s.Initiator = roomba.PhaseRun, "clean", 101, "localApp"
		s.LastCommand = roomba.LastCommand{Command: roomba.CmdStart, Time: t0.Unix(), MapID: "m1",
			Regions: []roomba.Region{{ID: "21", Type: "rid"}}}
	})
	evs := play(tr,
		step{0, d},
		step{10 * time.Second, start},
		step{12 * time.Minute, with(start, func(s *roomba.Status) { s.MissionMinutes = 11 })},
		step{13 * time.Minute, with(start, func(s *roomba.Status) { s.Phase, s.MissionMinutes = roomba.PhaseHmPostMsn, 12 })},
		step{14 * time.Minute, with(start, func(s *roomba.Status) { s.Phase, s.Cycle, s.MissionMinutes = roomba.PhaseCharge, "none", 0 })},
	)
	if names(evs) != MissionStartedEvent+","+MissionEndedEvent {
		t.Fatalf("events = %s", names(evs))
	}
	st := find(t, evs, MissionStartedEvent)
	if st["mission"] != 101 || st["initiator"] != InitiatorMyhome || st["map_id"] != "m1" ||
		strings.Join(st["regions"].([]string), ",") != "21" {
		t.Fatalf("started = %v", st)
	}
	end := find(t, evs, MissionEndedEvent)
	if end["outcome"] != OutcomeDone || end["mission_minutes"] != 12 || end["wall_minutes"] != 14 || end["mission"] != 101 ||
		end["map_id"] != "m1" || strings.Join(end["regions"].([]string), ",") != "21" {
		t.Fatalf("ended = %v", end)
	}
}

// The sequence measured on the NAS (2026-12-03, Salon clean): the cycle leaves
// none while nMssn still holds the previous mission's number, the robot raises
// it a few seconds later, and mssnM stays 0 in every push of a room clean. The
// ended event carries the robot's new number; the duration is wall_minutes.
func TestMissionNumberRaisedAfterStart(t *testing.T) {
	d := base()
	tr := &missionTracker{startSent: t0.Add(-5 * time.Second)}
	opening := with(d, func(s *roomba.Status) { s.Cycle, s.Initiator = "clean", "localApp" })
	running := with(opening, func(s *roomba.Status) { s.Phase, s.Mission = roomba.PhaseRun, 101 })
	evs := play(tr,
		step{0, d},
		step{5 * time.Second, opening},
		step{15 * time.Second, running},
		step{17 * time.Minute, with(running, func(s *roomba.Status) { s.Phase = roomba.PhaseHmPostMsn })},
		step{18 * time.Minute, with(running, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if names(evs) != MissionStartedEvent+","+MissionEndedEvent {
		t.Fatalf("events = %s", names(evs))
	}
	if st := find(t, evs, MissionStartedEvent); st["mission"] != 100 {
		t.Fatalf("started = %v (the number the robot reported at the start)", st)
	}
	end := find(t, evs, MissionEndedEvent)
	if end["mission"] != 101 || end["outcome"] != OutcomeDone || end["mission_minutes"] != 0 || end["wall_minutes"] != 18 {
		t.Fatalf("ended = %v", end)
	}
}

// The immediate abort seen on the i7 (error 224): a new nMssn with an error
// while the cycle stays none (see aborted() in clean_test.go).
func TestMissionImmediateAbort224(t *testing.T) {
	d := base()
	tr := &missionTracker{startSent: t0}
	evs := play(tr,
		step{0, d},
		step{3 * time.Second, with(d, func(s *roomba.Status) { s.Mission, s.Error = 101, 224 })},
	)
	if names(evs) != MissionStartedEvent+","+MissionEndedEvent {
		t.Fatalf("events = %s", names(evs))
	}
	end := find(t, evs, MissionEndedEvent)
	if end["outcome"] != OutcomeAborted || end["error"] != 224 {
		t.Fatalf("ended = %v", end)
	}
	// The error persists on the next push: no new mission.
	if more := tr.observe(with(d, func(s *roomba.Status) { s.Mission, s.Error, s.Battery = 101, 224, 90 }), t0.Add(time.Minute)); len(more) != 0 {
		t.Fatalf("extra events %s", names(more))
	}
}

func TestMissionStuck(t *testing.T) {
	d := base()
	run := with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 101 })
	stuck := with(run, func(s *roomba.Status) { s.Phase, s.Error = roomba.PhaseStuck, 17 })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Second, run},
		step{5 * time.Minute, stuck},
		step{6 * time.Minute, stuck}, // repeated: one stuck event only
		step{30 * time.Minute, with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission, s.Error = roomba.PhaseStop, "none", 101, 17 })},
	)
	if names(evs) != MissionStartedEvent+","+StuckEvent+","+MissionEndedEvent {
		t.Fatalf("events = %s", names(evs))
	}
	if e := evs[1]; e.severity != "warn" || e.data["error"] != 17 {
		t.Fatalf("stuck = %+v", e)
	}
	if end := find(t, evs, MissionEndedEvent); end["outcome"] != OutcomeStuck {
		t.Fatalf("ended = %v", end)
	}
}

func TestMissionStoppedByUser(t *testing.T) {
	d := base()
	run := with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 101 })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Second, run},
		step{2 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseStop })},
		step{3 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseHmUsrDock })},
		step{4 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if end := find(t, evs, MissionEndedEvent); end["outcome"] != OutcomeStopped || end["last_phase"] != roomba.PhaseHmUsrDock {
		t.Fatalf("ended = %v", end)
	}
}

// Measured on the NAS (2026-12-06): a mission started from the robot's CLEAN
// button, then picked up and put back on the dock by hand (no stop, no HOME)
// stays open (cycle clean, phase charge) until a stop; its last active phase
// is hmMidMsn. It did not finish its job, so it is "stopped", not "done".
func TestMissionSentHomeMidMissionIsStopped(t *testing.T) {
	d := base()
	run := with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 1077 })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Second, run},
		step{30 * time.Second, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseStop })},
		step{40 * time.Second, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseHmMidMsn })},
		step{time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseCharge })},
		step{4 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if end := find(t, evs, MissionEndedEvent); end["outcome"] != OutcomeStopped || end["last_phase"] != roomba.PhaseHmMidMsn {
		t.Fatalf("ended = %v", end)
	}
}

// A mid-mission recharge followed by a resume is still "done".
func TestMissionRechargeThenResumeIsDone(t *testing.T) {
	d := base()
	run := with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 101 })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Second, run},
		step{30 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseHmMidMsn })},
		step{31 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseCharge })},
		step{90 * time.Minute, run},
		step{100 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseHmPostMsn })},
		step{101 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if end := find(t, evs, MissionEndedEvent); end["outcome"] != OutcomeDone {
		t.Fatalf("ended = %v", end)
	}
}

// A pause then resume is not a stop.
func TestMissionPauseResumeIsDone(t *testing.T) {
	d := base()
	run := with(d, func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 101 })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Second, run},
		step{2 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseStop })},
		step{3 * time.Minute, run},
		step{9 * time.Minute, with(run, func(s *roomba.Status) { s.Phase = roomba.PhaseHmPostMsn })},
		step{10 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if end := find(t, evs, MissionEndedEvent); end["outcome"] != OutcomeDone {
		t.Fatalf("ended = %v", end)
	}
}

func TestBinFullThenEmptiedByAPerson(t *testing.T) {
	d := base()
	full := with(d, func(s *roomba.Status) { s.BinFull = true })
	evs := play(&missionTracker{},
		step{0, d},
		step{time.Minute, full},
		step{2 * time.Minute, with(full, func(s *roomba.Status) { s.BinPresent = false })},
		step{3 * time.Minute, with(d, func(s *roomba.Status) { s.BinPresent = false })},
		step{4 * time.Minute, d},
	)
	want := strings.Join([]string{BinFullEvent, BinRemovedEvent, BinEmptiedEvent, BinInsertedEvent}, ",")
	if names(evs) != want {
		t.Fatalf("events = %s, want %s", names(evs), want)
	}
	if evs[0].data["phase"] != roomba.PhaseCharge {
		t.Fatalf("bin_full = %v", evs[0].data)
	}
}

func TestMissionStartedFromTheApp(t *testing.T) {
	d := base()
	// The daemon's last start was long ago; the app starts a whole-house clean.
	tr := &missionTracker{startSent: t0.Add(-time.Hour)}
	run := with(d, func(s *roomba.Status) {
		s.Phase, s.Cycle, s.Mission, s.Initiator = roomba.PhaseRun, "clean", 101, "rmtApp"
		// A stale room-clean echo from yesterday must not be reported as this mission's regions.
		s.LastCommand = roomba.LastCommand{Command: roomba.CmdStart, Time: t0.Add(-24 * time.Hour).Unix(), MapID: "m1",
			Regions: []roomba.Region{{ID: "21", Type: "rid"}}}
	})
	evs := play(tr, step{0, d}, step{time.Second, run})
	st := find(t, evs, MissionStartedEvent)
	if st["initiator"] != InitiatorApp || st["robot_initiator"] != "rmtApp" {
		t.Fatalf("started = %v", st)
	}
	if _, ok := st["regions"]; ok {
		t.Fatalf("stale regions reported: %v", st)
	}
	// A whole-home clean: the end event names no regions either.
	evs = play(tr, step{2 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })})
	if end := find(t, evs, MissionEndedEvent); end["regions"] != nil || end["map_id"] != nil {
		t.Fatalf("whole-home clean ended with regions: %v", end)
	}
}

// A mission already running when the daemon starts is joined: no started
// event, and the end says so.
func TestMissionJoinedAtStartup(t *testing.T) {
	run := with(base(), func(s *roomba.Status) { s.Phase, s.Cycle, s.Mission = roomba.PhaseRun, "clean", 101 })
	tr := &missionTracker{}
	evs := play(tr,
		step{0, run},
		step{5 * time.Minute, with(run, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseCharge, "none" })},
	)
	if names(evs) != MissionEndedEvent {
		t.Fatalf("events = %s", names(evs))
	}
	if end := evs[0].data; end["joined"] != true || end["outcome"] != OutcomeDone {
		t.Fatalf("ended = %v", end)
	}
}

// Docking alone (no mission) records nothing.
func TestDockAloneIsNoMission(t *testing.T) {
	d := base()
	off := with(d, func(s *roomba.Status) { s.Phase = roomba.PhaseStop })
	evs := play(&missionTracker{},
		step{0, off},
		step{time.Second, with(off, func(s *roomba.Status) { s.Phase, s.Cycle = roomba.PhaseHmUsrDock, "dock" })},
		step{time.Minute, d},
	)
	if len(evs) != 0 {
		t.Fatalf("events = %s", names(evs))
	}
}

// Through the service: a room clean sent by the daemon, the robot runs and
// finishes; the events reach the recorder under the robot's name, not its BLID.
func TestServiceRecordsMissionEvents(t *testing.T) {
	h, c := cleanHarness(t, robotVer, func(h *harness, c *fakeClient, v string) {
		c.onChange(running(docked(robotVer)))
	})
	rec := &fakeRecorder{}
	h.svc.SetEventRecorder(rec)
	if _, err := h.svc.Clean(context.Background(), "", []string{"Cuisine"}); err != nil {
		t.Fatal(err)
	}
	c.onChange(docked(robotVer)) // back on the dock, mission 100 again is irrelevant: cycle none closes it
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var got []string
	for _, e := range rec.events {
		got = append(got, e.event)
		if strings.Contains(e.data+e.device, blid) {
			t.Fatal("event leaks the BLID")
		}
		if e.event == MissionStartedEvent {
			var d map[string]any
			if err := json.Unmarshal([]byte(e.data), &d); err != nil {
				t.Fatal(err)
			}
			if d["initiator"] != InitiatorMyhome || e.device != "Edmond" || e.component != "vacuum" {
				t.Fatalf("started = %+v", e)
			}
		}
	}
	want := CleanRequestEvent + "," + MissionStartedEvent + "," + MissionEndedEvent
	if strings.Join(got, ",") != want {
		t.Fatalf("events = %v, want %s", got, want)
	}
}
