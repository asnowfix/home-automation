// This file is the attendance decision (#916, plan phase 4): a pure state
// machine that turns station samples, human activity and the passing of time
// into one of three states, present, absent or unknown. It does no I/O and
// reads no clock: the caller passes the time with every input, so each rule is
// a table test (decide_test.go).
//
// API for the service (plan phase 5):
//
//	m := NewMachine(DefaultConfig(), now) // starts unknown, cause "start"
//	m.Sample(now, Sample{Private: n, Sources: up}) // after each station poll
//	m.Activity(now, cause)                // for each event Classify accepts
//	m.Tick(now)                           // every 10 s, so the holds expire
//	m.Status()                            // current state, since, cause
//
// Sample, Activity and Tick each return a Change and true when the state
// changed; the service then publishes it and records attendance.changed.
//
//	f := NewActivityFilter(activityDevices) // gates and inner doors, by device id
//	if cause, ok := f.Classify(Observation{...}); ok { m.Activity(now, cause) }
//
// Neither Machine nor ActivityFilter is safe for concurrent use: the service
// feeds both from one goroutine.
//
// Surviving a daemon restart: both have a JSON-serializable snapshot
// (MachineSnapshot, FilterSnapshot: exported fields with json tags; durations
// are integer nanoseconds, times RFC 3339). The service saves them as one
// overwritten row on every state change, at SIGTERM and every save period, and
// at start restores them if they are younger than its restore max age:
//
//	snap, fsnap := m.Snapshot(), f.Snapshot(now)              // save both
//
//	m, ok := RestoreMachine(cfg, snap, now, maxAge)           // ok=false: fresh, unknown/start
//	f, ok := RestoreActivityFilter(devices, fsnap, now, maxAge) // ok=false: fresh, no baselines
//
// A snapshot older than maxAge, or taken after now, is refused. A restored
// machine resumes exactly (same state, since and cause, same hold progress);
// the time between the snapshot and now counts as unhealthy, so it adds
// nothing to the holds. Until its first sample, a restored machine keeps its
// state for at most maxAge after the snapshot was taken; past that, or on a
// first sample that is unhealthy, it falls to unknown as a fresh one would.
// Stations or activity give present at once, as always. CauseRestored is for
// the service's attendance.changed event; the machine never sets it.
//
// The rules (docs/916-attendance-plan.md, "State machine" and "Health"):
//
//   - A non-zero private-station count, or any human activity, gives present at
//     once, whatever the previous state and whatever the health.
//   - present becomes absent only when the station count has been 0 for
//     StationsAbsentAfter, there has been no activity for QuietAfter, and every
//     source is up. Both holds count only healthy time.
//   - Losing health gives unknown, unless the stations still seen are non-zero,
//     or activity was seen less than QuietAfter ago (then present holds).
//   - unknown never becomes absent directly: losing health resets the station
//     hold, so absent needs a full StationsAbsentAfter of fresh healthy samples
//     after any outage, and after a start (the machine starts unknown with both
//     holds at zero).
package attendance

import (
	"strings"
	"time"
)

// State is the attendance answer.
type State string

const (
	Present State = "present"
	Absent  State = "absent"
	Unknown State = "unknown"
)

// Cause names what made the state change, as published on myhome/attendance.
type Cause string

const (
	CauseStart      Cause = "start"       // the machine was created
	CauseStations   Cause = "stations"    // a non-zero private-station count
	CauseGate       Cause = "gate"        // a switch command on a gate device
	CauseDoor       Cause = "door"        // an inner door changed state
	CauseButton     Cause = "button"      // a BLU button, or a switch changed by its wall button
	CauseInput      Cause = "input"       // a Gen2 input changed
	CauseQuiet      Cause = "quiet"       // the absence holds expired
	CauseSourceDown Cause = "source_down" // a station source stopped answering
	CauseRestored   Cause = "restored"    // the state was restored from a snapshot (service only)
)

// Config holds the hold times.
type Config struct {
	// StationsAbsentAfter is how long the private-station count must stay 0,
	// in healthy time, before absent (attendance.stations_absent_after).
	StationsAbsentAfter time.Duration
	// QuietAfter is how long without human activity, in healthy time, before
	// absent (attendance.quiet_after).
	QuietAfter time.Duration
}

// DefaultConfig returns the plan's defaults: 10 min of no station, 15 min of
// no activity.
func DefaultConfig() Config {
	return Config{StationsAbsentAfter: 10 * time.Minute, QuietAfter: 15 * time.Minute}
}

// Sample is one poll of the station sources.
type Sample struct {
	// Private is the number of distinct stations with a private (locally
	// administered) address over all sources, after keep-last.
	Private int
	// Sources maps each configured source (access point) to whether it is up,
	// i.e. answered within its keep-last allowance. An empty map means no
	// source is configured, which is never healthy.
	Sources map[string]bool
}

// Healthy reports whether at least one source is configured and every source
// is up.
func (s Sample) Healthy() bool {
	if len(s.Sources) == 0 {
		return false
	}
	for _, up := range s.Sources {
		if !up {
			return false
		}
	}
	return true
}

// Status is the current answer.
type Status struct {
	State State
	Since time.Time
	Cause Cause
}

// Change is one state change.
type Change struct {
	State   State
	Prev    State
	Cause   Cause
	At      time.Time
	PrevFor time.Duration // how long Prev lasted
}

// Machine is the attendance state machine. Create it with NewMachine.
type Machine struct {
	cfg Config

	status Status

	last     time.Time // time of the last input
	healthy  bool      // health from the last sample; false until one arrives
	stations int       // private count from the last sample

	zeroFor  time.Duration // healthy time with 0 stations
	quietFor time.Duration // healthy time without activity

	activityAt time.Time // last activity, zero if none since start

	// trustUntil is set by RestoreMachine: until the first sample, and no
	// later than this, the restored state is kept. Zero otherwise.
	trustUntil time.Time
	restoredAt time.Time // At of the restored snapshot, while trustUntil is set
}

// MachineSnapshot is everything a Machine needs to resume.
type MachineSnapshot struct {
	At         time.Time     `json:"at"`          // time of the last input the machine saw
	State      State         `json:"state"`       // current state
	Since      time.Time     `json:"since"`       // since when
	Cause      Cause         `json:"cause"`       // why
	ZeroFor    time.Duration `json:"zero_for"`    // healthy time with 0 stations, ns
	QuietFor   time.Duration `json:"quiet_for"`   // healthy time without activity, ns
	ActivityAt time.Time     `json:"activity_at"` // last activity; zero time if none
}

// Snapshot returns the machine's state for RestoreMachine. Its At is the time
// of the last input (the machine reads no clock).
//
// A restored machine that has not had a sample yet keeps the restored
// snapshot's At, so restarting again before any sample cannot renew its age.
func (m *Machine) Snapshot() MachineSnapshot {
	at := m.last
	if !m.trustUntil.IsZero() {
		at = m.restoredAt
	}
	return MachineSnapshot{
		At:         at,
		State:      m.status.State,
		Since:      m.status.Since,
		Cause:      m.status.Cause,
		ZeroFor:    m.zeroFor,
		QuietFor:   m.quietFor,
		ActivityAt: m.activityAt,
	}
}

// RestoreMachine resumes a machine from snap at now. It returns a fresh
// NewMachine(cfg, now) and false when snap is older than maxAge, was taken
// after now, or holds an invalid state.
func RestoreMachine(cfg Config, snap MachineSnapshot, now time.Time, maxAge time.Duration) (*Machine, bool) {
	if !fresh(snap.At, now, maxAge) || !validState(snap.State) || snap.ZeroFor < 0 || snap.QuietFor < 0 {
		return NewMachine(cfg, now), false
	}
	return &Machine{
		cfg:        cfg,
		status:     Status{State: snap.State, Since: snap.Since, Cause: snap.Cause},
		last:       now, // the gap snap.At..now is unhealthy: it adds nothing
		zeroFor:    snap.ZeroFor,
		quietFor:   snap.QuietFor,
		activityAt: snap.ActivityAt,
		trustUntil: snap.At.Add(maxAge),
		restoredAt: snap.At,
	}, true
}

// fresh reports whether a snapshot taken at at may be restored at now.
func fresh(at, now time.Time, maxAge time.Duration) bool {
	return !now.Before(at) && now.Sub(at) <= maxAge
}

func validState(s State) bool { return s == Present || s == Absent || s == Unknown }

// NewMachine returns a machine started at now, in unknown with cause start.
// No sample has been seen yet, so it is unhealthy until the first one.
func NewMachine(cfg Config, now time.Time) *Machine {
	return &Machine{
		cfg:    cfg,
		status: Status{State: Unknown, Since: now, Cause: CauseStart},
		last:   now,
	}
}

// Status returns the current state, since when, and why.
func (m *Machine) Status() Status { return m.status }

// Sample feeds one station poll.
func (m *Machine) Sample(now time.Time, s Sample) (Change, bool) {
	m.advance(now)
	m.trustUntil = time.Time{} // a fresh sample replaces a restored state's trust
	healthy := s.Healthy()
	if !healthy {
		// Stations unseen during an outage are not "0 stations": the station
		// hold starts again from fresh healthy samples.
		m.zeroFor = 0
	}
	m.healthy = healthy
	m.stations = s.Private
	if s.Private > 0 {
		m.zeroFor = 0
	}
	return m.evaluate(now, "")
}

// Activity feeds one human-activity event (see ActivityFilter.Classify).
func (m *Machine) Activity(now time.Time, cause Cause) (Change, bool) {
	m.advance(now)
	m.quietFor = 0
	m.activityAt = now
	return m.evaluate(now, cause)
}

// Tick lets time pass with no new input, so the holds can expire.
func (m *Machine) Tick(now time.Time) (Change, bool) {
	m.advance(now)
	if !m.trustUntil.IsZero() {
		if !now.After(m.trustUntil) {
			return Change{}, false // restored, waiting for the first sample
		}
		m.trustUntil = time.Time{}
	}
	return m.evaluate(now, "")
}

// advance adds the time since the last input to the holds, under the
// conditions that held during it. A clock going backwards adds nothing.
func (m *Machine) advance(now time.Time) {
	dt := now.Sub(m.last)
	if dt > 0 {
		m.last = now
	} else {
		dt = 0
	}
	if !m.healthy {
		return // the holds count only healthy time
	}
	m.quietFor += dt
	if m.stations == 0 {
		m.zeroFor += dt
	}
}

// evaluate applies the rules. activity is the cause of an activity fed by this
// call, or "".
func (m *Machine) evaluate(now time.Time, activity Cause) (Change, bool) {
	cur := m.status.State
	switch {
	case activity != "":
		return m.set(now, Present, activity)
	case m.stations > 0:
		return m.set(now, Present, CauseStations)
	case !m.healthy:
		if cur == Present && !m.activityAt.IsZero() && now.Sub(m.activityAt) < m.cfg.QuietAfter {
			return Change{}, false // recent activity still says somebody is home
		}
		if cur == Unknown {
			return Change{}, false
		}
		return m.set(now, Unknown, CauseSourceDown)
	case m.zeroFor >= m.cfg.StationsAbsentAfter && m.quietFor >= m.cfg.QuietAfter:
		return m.set(now, Absent, CauseQuiet)
	default:
		// Healthy, no station, holds not expired yet: each state stays as it
		// is (unknown waits for the holds; absent stays absent).
		return Change{}, false
	}
}

func (m *Machine) set(now time.Time, s State, cause Cause) (Change, bool) {
	prev := m.status
	if prev.State == s {
		return Change{}, false
	}
	m.status = Status{State: s, Since: now, Cause: cause}
	return Change{State: s, Prev: prev.State, Cause: cause, At: now, PrevFor: now.Sub(prev.Since)}, true
}

// Observation is one device event, as the activity listeners see it. It
// mirrors an events.db row: DeviceID, Component (e.g. "input:0", "switch:0",
// "window:0", "button:0", "motion:0") and Event (e.g. "switch.on",
// "window.opened", "button.push"), plus the fields classification needs.
type Observation struct {
	DeviceID  string
	Component string
	Event     string
	// Source is a switch's reported trigger ("button", "loopback", "SHC",
	// "timer", ...), empty when unknown.
	Source string
	// State is the input state carried by a status report, when there is one
	// (e.g. "true"/"false"); empty for a pure event such as a push.
	State string
}

// ActivityFilter decides which observations are human activity. It keeps the
// last state of each door and input, so a re-reported state is not counted.
type ActivityFilter struct {
	devices map[string]bool   // configured gate and inner-door devices
	last    map[string]string // device/component -> last state
}

// NewActivityFilter returns a filter for the configured activity devices (the
// gate devices and inner-door sensors, by device id).
func NewActivityFilter(devices []string) *ActivityFilter {
	f := &ActivityFilter{devices: map[string]bool{}, last: map[string]string{}}
	for _, d := range devices {
		f.devices[d] = true
	}
	return f
}

// Classify reports whether o is human activity, and its cause:
//
//   - any switch change on a configured device is a gate command (gate);
//   - elsewhere, a switch change counts only with source "button" (button);
//     loopback (device scripts), SHC (cloud), timer and others do not;
//   - a state change of a configured door/window sensor counts (door); a
//     re-reported state does not, and the first state seen after a start is a
//     baseline, not a change;
//   - a BLU button press counts (button);
//   - a Gen2 input change counts (input); a status report repeating the last
//     state does not;
//   - motion never counts: the motion sensors are outdoors.
func (f *ActivityFilter) Classify(o Observation) (Cause, bool) {
	switch {
	case strings.HasPrefix(o.Component, "motion:") || strings.HasPrefix(o.Event, "motion."):
		return "", false
	case o.Event == "button.push":
		return CauseButton, true
	case strings.HasPrefix(o.Component, "switch:"):
		if o.Event != "switch.on" && o.Event != "switch.off" {
			return "", false
		}
		if f.devices[o.DeviceID] {
			return CauseGate, true
		}
		if o.Source == "button" {
			return CauseButton, true
		}
		return "", false
	case o.Event == "window.opened" || o.Event == "window.closed":
		if !f.devices[o.DeviceID] {
			return "", false
		}
		if f.changed(o.DeviceID+"/"+o.Component, o.Event) {
			return CauseDoor, true
		}
		return "", false
	case strings.HasPrefix(o.Component, "input:"):
		if o.State == "" {
			return CauseInput, true // an event (push, toggle) is a change by itself
		}
		if f.changed(o.DeviceID+"/"+o.Component, o.State) {
			return CauseInput, true
		}
		return "", false
	}
	return "", false
}

// FilterSnapshot is the last state of each door and input an ActivityFilter
// has seen, so the first change after a restart counts.
type FilterSnapshot struct {
	At   time.Time         `json:"at"`   // when it was taken
	Last map[string]string `json:"last"` // "<device id>/<component>" -> last state
}

// Snapshot returns the filter's baselines, stamped at now (the filter reads no
// clock and Classify takes no time, so the caller gives it).
func (f *ActivityFilter) Snapshot(now time.Time) FilterSnapshot {
	last := make(map[string]string, len(f.last))
	for k, v := range f.last {
		last[k] = v
	}
	return FilterSnapshot{At: now, Last: last}
}

// RestoreActivityFilter returns a filter for devices with the baselines of
// snap. It returns a fresh NewActivityFilter(devices) and false when snap is
// older than maxAge or was taken after now.
func RestoreActivityFilter(devices []string, snap FilterSnapshot, now time.Time, maxAge time.Duration) (*ActivityFilter, bool) {
	f := NewActivityFilter(devices)
	if !fresh(snap.At, now, maxAge) {
		return f, false
	}
	for k, v := range snap.Last {
		f.last[k] = v
	}
	return f, true
}

// changed records state for key and reports whether it differs from a
// previously recorded one. The first state seen is a baseline.
func (f *ActivityFilter) changed(key, state string) bool {
	prev, seen := f.last[key]
	f.last[key] = state
	return seen && prev != state
}
