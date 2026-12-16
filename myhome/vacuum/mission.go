package vacuum

import (
	"context"
	"encoding/json"
	"time"

	"github.com/asnowfix/home-automation/pkg/roomba"
)

// Events recorded from the robot's state pushes (#917), whoever started the
// mission: the web UI, the CLI, the iRobot app or the robot's button. They are
// the measurements the vacuum agenda (#839) is tuned from.
const (
	MissionStartedEvent = "vacuum.mission_started"
	MissionEndedEvent   = "vacuum.mission_ended"
	BinFullEvent        = "vacuum.bin_full"
	BinEmptiedEvent     = "vacuum.bin_emptied"
	BinRemovedEvent     = "vacuum.bin_removed"
	BinInsertedEvent    = "vacuum.bin_inserted"
	StuckEvent          = "vacuum.stuck"
)

// Mission outcomes, in vacuum.mission_ended. "interrupted" (an agenda mission
// docked because somebody came home) is reserved for the scheduler (#919).
const (
	OutcomeDone    = "done"
	OutcomeAborted = "aborted"
	OutcomeStuck   = "stuck"
	OutcomeStopped = "stopped"
)

// Mission initiators. The robot reports "localApp" for the daemon's own
// commands and for the iRobot app on the LAN alike, so a mission opening soon
// after the daemon sent a start is attributed to the daemon instead.
const (
	InitiatorMyhome = "myhome"
	InitiatorApp    = "app"
)

// startAttribution is how long after the daemon sends a start a new mission
// is still attributed to it. The robot answers within seconds (docs/vacuum-plan.md).
var startAttribution = 2 * time.Minute

// mission is the mission currently open, as seen from the state pushes.
type mission struct {
	number    int // nMssn, the latest seen: the robot raises it after the mission opens
	started   time.Time
	joined    bool // already running when the daemon first saw the robot
	initiator string
	ran       bool     // phase run was seen
	stuck     bool     // phase stuck was seen
	lastPhase string   // the last phase other than charge
	minutes   int      // largest mssnM seen
	errorCode int      // last non-zero error seen
	regions   []string // region ids of the room clean that opened it; nil for a whole-home clean
	mapID     string   // map of those regions
}

// missionTracker turns successive robot states into events. It is not safe
// for concurrent use: the service calls it under its lock.
type missionTracker struct {
	prev      *roomba.Status
	open      *mission
	startSent time.Time // when the daemon last sent a start or a room clean
}

// trackedEvent is one event to record: name, severity and JSON-able data.
type trackedEvent struct {
	name     string
	severity string
	data     map[string]any
}

// active reports whether the cycle is one a mission runs in. "dock" and
// "evac" alone do not open a mission: the robot can be sent home, or empty
// itself, outside of one.
func active(cycle string) bool { return cycle != "" && cycle != "none" }

func opens(cycle string) bool { return active(cycle) && cycle != "dock" && cycle != "evac" }

// observe records the transition from the previous state to cur and returns
// the events it produces. The first state seen after the daemon starts only
// sets the baseline, except that a mission already running is joined.
func (t *missionTracker) observe(cur roomba.Status, now time.Time) []trackedEvent {
	prev := t.prev
	c := cur
	t.prev = &c
	if prev == nil {
		if active(cur.Cycle) {
			t.open = &mission{number: cur.Mission, started: now, joined: true, initiator: initiator(cur, time.Time{}, now)}
			t.update(cur)
		}
		return nil
	}

	var out []trackedEvent
	if cur.BinFull != prev.BinFull {
		name := BinEmptiedEvent
		if cur.BinFull {
			name = BinFullEvent
		}
		out = append(out, trackedEvent{name, "info", map[string]any{"phase": cur.Phase}})
	}
	if cur.BinPresent != prev.BinPresent {
		name := BinRemovedEvent
		if cur.BinPresent {
			name = BinInsertedEvent
		}
		out = append(out, trackedEvent{name, "info", map[string]any{"phase": cur.Phase}})
	}
	if cur.Phase == roomba.PhaseStuck && prev.Phase != roomba.PhaseStuck {
		out = append(out, trackedEvent{StuckEvent, "warn", map[string]any{"error": cur.Error, "mission": cur.Mission}})
	}

	if t.open == nil && (opens(cur.Cycle) || cur.Mission != prev.Mission && cur.Mission != 0) {
		t.open = &mission{number: cur.Mission, started: now, initiator: initiator(cur, t.startSent, now)}
		data := map[string]any{
			"mission": cur.Mission, "initiator": t.open.initiator, "robot_initiator": cur.Initiator,
			"cycle": cur.Cycle, "phase": cur.Phase,
		}
		if ids, mapID := roomClean(cur.LastCommand, now); ids != nil {
			t.open.regions, t.open.mapID = ids, mapID
			data["regions"], data["map_id"] = ids, mapID
		}
		out = append(out, trackedEvent{MissionStartedEvent, "info", data})
	}
	if t.open != nil {
		t.update(cur)
		if !active(cur.Cycle) {
			out = append(out, t.close(cur, now))
		}
	}
	return out
}

func (t *missionTracker) update(cur roomba.Status) {
	m := t.open
	// Measured on the NAS (2026-12-03, Salon clean): the robot raised nMssn
	// from 1075 to 1076 a few seconds after the cycle left none, so the number
	// seen when the mission opens is the previous mission's. Keep the latest.
	if cur.Mission != 0 {
		m.number = cur.Mission
	}
	switch cur.Phase {
	case roomba.PhaseRun:
		m.ran = true
	case roomba.PhaseStuck:
		m.stuck = true
	}
	if cur.Phase != roomba.PhaseCharge && cur.Phase != "" {
		m.lastPhase = cur.Phase
	}
	if cur.MissionMinutes > m.minutes {
		m.minutes = cur.MissionMinutes
	}
	if cur.Error != 0 {
		m.errorCode = cur.Error
	}
}

func (t *missionTracker) close(cur roomba.Status, now time.Time) trackedEvent {
	m := t.open
	t.open = nil
	data := map[string]any{
		"mission": m.number, "outcome": m.outcome(cur), "mission_minutes": m.minutes,
		"wall_minutes": int(now.Sub(m.started).Round(time.Minute) / time.Minute),
		"error":        m.errorCode, "initiator": m.initiator, "last_phase": m.lastPhase,
	}
	if m.joined {
		data["joined"] = true
	}
	// The rooms the mission was asked to clean, so the last clean of each room
	// can be credited from the end event (#932). The robot does not report
	// which of them it finished: only a "done" outcome covers them all.
	if m.regions != nil {
		data["regions"], data["map_id"] = m.regions, m.mapID
	}
	return trackedEvent{MissionEndedEvent, "info", data}
}

func (m *mission) outcome(end roomba.Status) string {
	switch {
	case m.stuck:
		return OutcomeStuck
	case end.Error != 0 || !m.ran && m.errorCode != 0:
		return OutcomeAborted
	// hmMidMsn as the last phase: sent home mid-mission and never resumed
	// (measured 2026-12-06, robot put on its dock by hand mid-mission; a recharge that resumes ends
	// on run or hmPostMsn instead).
	case !m.ran, m.lastPhase == roomba.PhaseStop, m.lastPhase == roomba.PhaseHmUsrDock,
		m.lastPhase == roomba.PhaseHmMidMsn:
		return OutcomeStopped
	}
	return OutcomeDone
}

// initiator names who started the mission: the daemon when it sent a start
// within startAttribution, otherwise the robot's own report ("rmtApp" and
// "localApp" are the iRobot app; "manual" is the robot's button, "schedule"
// an app schedule).
func initiator(cur roomba.Status, startSent, now time.Time) string {
	if !startSent.IsZero() && now.Sub(startSent) <= startAttribution {
		return InitiatorMyhome
	}
	switch cur.Initiator {
	case "rmtApp", "localApp":
		return InitiatorApp
	case "":
		return "unknown"
	}
	return cur.Initiator
}

// roomClean returns the region ids and map of the robot's last command when it
// is a room clean sent close to now, or nil (a whole-home clean, or a stale echo).
func roomClean(lc roomba.LastCommand, now time.Time) ([]string, string) {
	if lc.Command != roomba.CmdStart || !recent(lc.Time, now) || len(lc.Regions) == 0 {
		return nil, ""
	}
	ids := make([]string, len(lc.Regions))
	for i, r := range lc.Regions {
		ids[i] = r.ID
	}
	return ids, lc.MapID
}

// recent reports whether a robot-echoed command time (unix seconds) is close
// enough to now to describe the mission that is opening.
func recent(unix int64, now time.Time) bool {
	if unix <= 0 {
		return false
	}
	d := now.Sub(time.Unix(unix, 0))
	return d > -startAttribution && d <= startAttribution
}

// noteStart remembers that the daemon is about to start a mission on r.
func (s *Service) noteStart(r *robot) {
	s.mu.Lock()
	r.missions.startSent = time.Now()
	s.mu.Unlock()
}

// recordTracked persists events produced by the mission tracker. A failure is
// logged and does not affect the robot.
func (s *Service) recordTracked(r *robot, evs []trackedEvent) {
	if len(evs) == 0 {
		return
	}
	s.mu.Lock()
	rec, name := s.recorder, r.rec.Name
	s.mu.Unlock()
	for _, e := range evs {
		s.log.Info("Robot event", "robot", name, "event", e.name, "data", e.data)
		if e.name == MissionEndedEvent {
			s.creditMission(r, e.data) // #918: only a mission that ended done credits a room
		}
		if rec == nil {
			continue
		}
		b, err := json.Marshal(e.data)
		if err != nil {
			s.log.Error(err, "Failed to marshal vacuum event", "event", e.name)
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		if err := rec.RecordEvent(ctx, name, "vacuum", e.name, e.severity, string(b)); err != nil {
			s.log.Error(err, "Failed to record vacuum event", "event", e.name)
		}
		cancel()
	}
}
