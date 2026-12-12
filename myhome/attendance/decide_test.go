package attendance

import (
	"encoding/json"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)

// step is one input to the machine, at t0+at.
type step struct {
	at       time.Duration
	kind     string // "sample", "activity", "tick"
	private  int
	sources  map[string]bool
	activity Cause
	want     State // state after the step
}

var (
	allUp  = map[string]bool{"192.168.1.10": true, "192.168.1.11": true}
	oneOut = map[string]bool{"192.168.1.10": true, "192.168.1.11": false}
	none   = map[string]bool{}
)

func sample(at time.Duration, n int, src map[string]bool, want State) step {
	return step{at: at, kind: "sample", private: n, sources: src, want: want}
}
func act(at time.Duration, c Cause, want State) step {
	return step{at: at, kind: "activity", activity: c, want: want}
}
func tick(at time.Duration, want State) step { return step{at: at, kind: "tick", want: want} }

const minute = time.Minute

// emptyHouse samples 0 stations with every source up, every minute, from
// `from` to `to` inclusive, expecting want until (excluded) flipAt and
// then flipTo.
func emptyHouse(from, to, flipAt time.Duration, want, flipTo State) []step {
	var s []step
	for at := from; at <= to; at += minute {
		w := want
		if at >= flipAt {
			w = flipTo
		}
		s = append(s, sample(at, 0, allUp, w))
	}
	return s
}

func run(t *testing.T, steps []step) *Machine {
	t.Helper()
	m := NewMachine(DefaultConfig(), t0)
	if got := m.Status(); got.State != Unknown || got.Cause != CauseStart {
		t.Fatalf("start: got %v/%v, want unknown/start", got.State, got.Cause)
	}
	for i, s := range steps {
		now := t0.Add(s.at)
		switch s.kind {
		case "sample":
			m.Sample(now, Sample{Private: s.private, Sources: s.sources})
		case "activity":
			m.Activity(now, s.activity)
		case "tick":
			m.Tick(now)
		}
		if got := m.Status().State; got != s.want {
			t.Fatalf("step %d (%s at +%v): state %v, want %v", i, s.kind, s.at, got, s.want)
		}
	}
	return m
}

func TestMachine_Rules(t *testing.T) {
	cat := func(parts ...[]step) []step {
		var all []step
		for _, p := range parts {
			all = append(all, p...)
		}
		return all
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{"restart starts unknown and stays unknown before the holds",
			// healthy and empty from the start: absent only once 15 min of
			// quiet (the longer hold) have passed, never before.
			emptyHouse(0, 20*minute, 15*minute, Unknown, Absent)},
		{"no absent before the station hold after start even when quiet",
			// 0 stations and no activity: nothing before 10 min of samples.
			cat(emptyHouse(0, 9*minute, 99*minute, Unknown, Unknown),
				[]step{tick(9*minute+59*time.Second, Unknown)})},
		{"station seen gives present at once, from unknown",
			[]step{sample(0, 1, allUp, Present)}},
		{"activity gives present at once, from unknown and before any sample",
			[]step{act(10*time.Second, CauseGate, Present)}},
		{"present becomes absent after 10 minute of 0 stations and 15 minute quiet",
			cat([]step{sample(0, 2, allUp, Present), act(1*minute, CauseGate, Present)},
				// stations 0 from +2 min; quiet since +1 min, so absent at +16 min.
				emptyHouse(2*minute, 20*minute, 16*minute, Present, Absent))},
		{"station hold is the binding one when activity is old",
			cat([]step{sample(0, 3, allUp, Present)},
				emptyHouse(20*minute, 35*minute, 30*minute, Present, Absent))},
		{"a station gap shorter than the hold gives no absent",
			cat([]step{sample(0, 1, allUp, Present)},
				emptyHouse(20*minute, 29*minute, 99*minute, Present, Present),
				[]step{sample(30*minute, 1, allUp, Present)},
				emptyHouse(31*minute, 40*minute, 99*minute, Present, Present))},
		{"activity during the quiet hold restarts it",
			cat([]step{sample(0, 1, allUp, Present)},
				emptyHouse(1*minute, 10*minute, 99*minute, Present, Present),
				[]step{act(10*minute+30*time.Second, CauseDoor, Present)},
				// stations hold met at +11 min, quiet only at +25:30.
				emptyHouse(11*minute, 25*minute, 99*minute, Present, Present),
				[]step{tick(25*minute+30*time.Second, Absent)})},
		{"each activity cause ends absent",
			cat(emptyHouse(0, 15*minute, 15*minute, Unknown, Absent),
				[]step{act(16*minute, CauseGate, Present)},
				emptyHouse(17*minute, 31*minute, 31*minute, Present, Absent),
				[]step{act(32*minute, CauseDoor, Present)},
				emptyHouse(33*minute, 47*minute, 47*minute, Present, Absent),
				[]step{act(48*minute, CauseButton, Present)},
				emptyHouse(49*minute, 63*minute, 63*minute, Present, Absent),
				[]step{act(64*minute, CauseInput, Present)})},
		{"a station ends absent",
			cat(emptyHouse(0, 15*minute, 15*minute, Unknown, Absent),
				[]step{sample(16*minute, 1, allUp, Present)})},
		{"losing health gives unknown, from present",
			[]step{sample(0, 1, allUp, Present), sample(1*minute, 0, oneOut, Unknown)}},
		{"losing health gives unknown, from absent",
			cat(emptyHouse(0, 15*minute, 15*minute, Unknown, Absent),
				[]step{sample(16*minute, 0, oneOut, Unknown)})},
		{"no absent while unhealthy, however long",
			cat([]step{sample(0, 1, allUp, Present)},
				[]step{sample(1*minute, 0, oneOut, Unknown)},
				[]step{sample(60*minute, 0, oneOut, Unknown), tick(120*minute, Unknown)})},
		{"unknown never becomes absent directly when health returns",
			// 9 min of healthy empty samples, an outage, then health back:
			// the station hold starts again, so absent needs 10 fresh minutes.
			cat(emptyHouse(0, 9*minute, 99*minute, Unknown, Unknown),
				[]step{sample(10*minute, 0, oneOut, Unknown)},
				emptyHouse(30*minute, 40*minute, 40*minute, Unknown, Absent))},
		{"hold times count only healthy time",
			// healthy empty 0..5 min, outage 5..60 min, healthy again from 60:
			// absent at 60+10 min (stations hold restarted), not at 60.
			cat(emptyHouse(0, 5*minute, 99*minute, Unknown, Unknown),
				[]step{sample(6*minute, 0, oneOut, Unknown), sample(59*minute, 0, oneOut, Unknown)},
				emptyHouse(60*minute, 70*minute, 70*minute, Unknown, Absent))},
		{"quiet hold counts only healthy time",
			// activity at 0, then unhealthy for an hour: the quiet hold has
			// not advanced, so after health returns absent needs 15 min.
			cat([]step{sample(0, 0, oneOut, Unknown), act(0, CauseGate, Present)},
				[]step{tick(20*minute, Unknown), sample(60*minute, 0, oneOut, Unknown)},
				emptyHouse(61*minute, 76*minute, 76*minute, Unknown, Absent))},
		{"stations seen while a source is down still give present",
			[]step{sample(0, 2, oneOut, Present), sample(1*minute, 1, oneOut, Present)}},
		{"activity while unhealthy gives present, held for the quiet time",
			[]step{sample(0, 0, oneOut, Unknown), act(1*minute, CauseInput, Present),
				tick(15*minute, Present), tick(16*minute, Unknown)}},
		{"no source configured stays unknown",
			[]step{sample(0, 0, none, Unknown), sample(30*minute, 0, none, Unknown),
				tick(60*minute, Unknown)}},
		{"no source configured: activity still gives present",
			[]step{sample(0, 0, none, Unknown), act(1*minute, CauseButton, Present)}},
		{"a clock going backwards adds no hold time",
			cat(emptyHouse(0, 5*minute, 99*minute, Unknown, Unknown),
				[]step{sample(-10*minute, 0, allUp, Unknown)},
				emptyHouse(6*minute, 15*minute, 15*minute, Unknown, Absent))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { run(t, tt.steps) })
	}
}

func TestMachine_ChangeReport(t *testing.T) {
	m := NewMachine(DefaultConfig(), t0)
	if _, ok := m.Tick(t0.Add(time.Minute)); ok {
		t.Fatal("tick with no input changed the state")
	}
	c, ok := m.Sample(t0.Add(2*time.Minute), Sample{Private: 1, Sources: allUp})
	if !ok {
		t.Fatal("no change on first station")
	}
	want := Change{State: Present, Prev: Unknown, Cause: CauseStations, At: t0.Add(2 * time.Minute), PrevFor: 2 * time.Minute}
	if c != want {
		t.Fatalf("change %+v, want %+v", c, want)
	}
	if _, ok := m.Sample(t0.Add(3*time.Minute), Sample{Private: 2, Sources: allUp}); ok {
		t.Fatal("present -> present reported as a change")
	}
	if _, ok := m.Activity(t0.Add(4*time.Minute), CauseGate); ok {
		t.Fatal("activity while present reported as a change")
	}
	st := m.Status()
	if st.State != Present || st.Cause != CauseStations || !st.Since.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("status %+v", st)
	}
	// Health lost more than QuietAfter after the last activity: unknown.
	c, ok = m.Sample(t0.Add(20*time.Minute), Sample{Private: 0, Sources: oneOut})
	if !ok || c.Cause != CauseSourceDown || c.State != Unknown || c.PrevFor != 18*time.Minute {
		t.Fatalf("health loss: %+v %v", c, ok)
	}
	// Absent is reported with cause quiet.
	m = NewMachine(DefaultConfig(), t0)
	var last Change
	for at := time.Duration(0); at <= 15*time.Minute; at += time.Minute {
		if c, ok := m.Sample(t0.Add(at), Sample{Sources: allUp}); ok {
			last = c
		}
	}
	if last.State != Absent || last.Cause != CauseQuiet || last.Prev != Unknown {
		t.Fatalf("absent change %+v", last)
	}
}

func TestSample_Healthy(t *testing.T) {
	tests := []struct {
		name string
		src  map[string]bool
		want bool
	}{
		{"nil", nil, false},
		{"empty", none, false},
		{"all up", allUp, true},
		{"one down", oneOut, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Sample{Sources: tt.src}).Healthy(); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestActivityFilter_Classify(t *testing.T) {
	const (
		gate  = "shellypro1-gate"
		door  = "shellyblu-door"
		other = "shellyplus1-light"
	)
	type obs struct {
		o    Observation
		want Cause // "" means not activity
	}
	sw := func(dev, ev, src string) Observation {
		return Observation{DeviceID: dev, Component: "switch:0", Event: ev, Source: src}
	}
	win := func(dev, ev string) Observation {
		return Observation{DeviceID: dev, Component: "window:0", Event: ev}
	}
	in := func(dev, ev, state string) Observation {
		return Observation{DeviceID: dev, Component: "input:0", Event: ev, State: state}
	}
	tests := []struct {
		name string
		seq  []obs
	}{
		{"gate command counts, any source", []obs{
			{sw(gate, "switch.on", "SHC"), CauseGate},
			{sw(gate, "switch.off", "timer"), CauseGate},
			{sw(gate, "switch.on", ""), CauseGate},
		}},
		{"switch changed by its wall button counts", []obs{
			{sw(other, "switch.on", "button"), CauseButton},
			{sw(other, "switch.off", "button"), CauseButton},
		}},
		{"automatic switch sources do not count", []obs{
			{sw(other, "switch.on", "loopback"), ""},
			{sw(other, "switch.on", "SHC"), ""},
			{sw(other, "switch.off", "timer"), ""},
			{sw(other, "switch.on", ""), ""},
		}},
		{"non on/off switch events do not count", []obs{
			{Observation{DeviceID: gate, Component: "switch:0", Event: "switch.active_power_change"}, ""},
		}},
		{"door: first state is a baseline, a change counts, a re-report does not", []obs{
			{win(door, "window.closed"), ""},
			{win(door, "window.closed"), ""},
			{win(door, "window.opened"), CauseDoor},
			{win(door, "window.opened"), ""},
			{win(door, "window.closed"), CauseDoor},
		}},
		{"unconfigured door sensor does not count", []obs{
			{win(other, "window.closed"), ""},
			{win(other, "window.opened"), ""},
		}},
		{"BLU button counts", []obs{
			{Observation{DeviceID: "shellyblu-button", Component: "button:0", Event: "button.push"}, CauseButton},
			{Observation{DeviceID: "shellyblu-button", Component: "button:0", Event: "button.push"}, CauseButton},
		}},
		{"Gen2 input event counts", []obs{
			{in(other, "single_push", ""), CauseInput},
			{in(other, "toggle", ""), CauseInput},
		}},
		{"Gen2 input state: change counts, repeat does not", []obs{
			{in(other, "", "false"), ""},
			{in(other, "", "false"), ""},
			{in(other, "", "true"), CauseInput},
			{in(other, "", "true"), ""},
		}},
		{"motion never counts", []obs{
			{Observation{DeviceID: door, Component: "motion:0", Event: "motion.detected"}, ""},
			{Observation{DeviceID: "shellyblu-motion", Component: "motion:0", Event: "motion.cleared"}, ""},
		}},
		{"other events do not count", []obs{
			{Observation{DeviceID: other, Component: "temperature:0", Event: "temperature.change"}, ""},
			{Observation{DeviceID: door, Component: "battery", Event: "battery.low"}, ""},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := NewActivityFilter([]string{gate, door})
			for i, s := range tt.seq {
				got, ok := f.Classify(s.o)
				if ok != (s.want != "") || got != s.want {
					t.Fatalf("obs %d %+v: got %q/%v, want %q", i, s.o, got, ok, s.want)
				}
			}
		})
	}
}

// jsonRoundTrip passes v through JSON, as the service's myhome.db row does.
func jsonRoundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// absentMachine returns a machine that went absent at t0+15 min, last fed at
// t0+20 min.
func absentMachine(t *testing.T) *Machine {
	t.Helper()
	m := NewMachine(DefaultConfig(), t0)
	for at := time.Duration(0); at <= 20*minute; at += minute {
		m.Sample(t0.Add(at), Sample{Sources: allUp})
	}
	if st := m.Status(); st.State != Absent || !st.Since.Equal(t0.Add(15*minute)) {
		t.Fatalf("setup: %+v", st)
	}
	return m
}

const maxAge = 5 * minute

func TestRestoreMachine_Age(t *testing.T) {
	snapAt := t0.Add(20 * minute)
	tests := []struct {
		name   string
		now    time.Time
		wantOK bool
	}{
		{"same instant resumes", snapAt, true},
		{"fresh resumes", snapAt.Add(30 * time.Second), true},
		{"exactly max age resumes", snapAt.Add(maxAge), true},
		{"stale is refused", snapAt.Add(maxAge + time.Second), false},
		{"future is refused", snapAt.Add(-time.Second), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := jsonRoundTrip(t, absentMachine(t).Snapshot())
			if !snap.At.Equal(snapAt) {
				t.Fatalf("snapshot At %v, want %v", snap.At, snapAt)
			}
			m, ok := RestoreMachine(DefaultConfig(), snap, tt.now, maxAge)
			if ok != tt.wantOK {
				t.Fatalf("ok %v, want %v", ok, tt.wantOK)
			}
			st := m.Status()
			if ok {
				if st.State != Absent || st.Cause != CauseQuiet || !st.Since.Equal(t0.Add(15*minute)) {
					t.Fatalf("resumed status %+v, want absent/quiet since t0+15m", st)
				}
			} else if st.State != Unknown || st.Cause != CauseStart || !st.Since.Equal(tt.now) {
				t.Fatalf("refused status %+v, want unknown/start since now", st)
			}
		})
	}
}

func TestRestoreMachine_InvalidState(t *testing.T) {
	snap := absentMachine(t).Snapshot()
	snap.State = "away"
	if _, ok := RestoreMachine(DefaultConfig(), snap, snap.At, maxAge); ok {
		t.Fatal("restored an invalid state")
	}
}

func TestRestoreMachine_Rules(t *testing.T) {
	snapAt := t0.Add(20 * minute)
	restoreAt := snapAt.Add(time.Minute)
	type input struct {
		at       time.Duration // after restoreAt
		kind     string
		private  int
		sources  map[string]bool
		activity Cause
		want     State
	}
	tests := []struct {
		name  string
		steps []input
	}{
		{"restored absent: a station gives present", []input{
			{at: 30 * time.Second, kind: "sample", private: 1, sources: allUp, want: Present}}},
		{"restored absent: activity gives present before any sample", []input{
			{at: 5 * time.Second, kind: "activity", activity: CauseGate, want: Present}}},
		{"restored absent: a healthy empty sample keeps absent", []input{
			{at: 10 * time.Second, kind: "tick", want: Absent},
			{at: 50 * time.Second, kind: "sample", sources: allUp, want: Absent},
			{at: 30 * minute, kind: "tick", want: Absent}}},
		{"restored absent: an unhealthy first sample gives unknown", []input{
			{at: 50 * time.Second, kind: "sample", sources: oneOut, want: Unknown}}},
		{"restored absent: no sample within max age gives unknown", []input{
			{at: 10 * time.Second, kind: "tick", want: Absent},
			{at: 4 * minute, kind: "tick", want: Absent}, // snapshot age 5 min: still trusted
			{at: 4*minute + 10*time.Second, kind: "tick", want: Unknown}}},
		{"restored absent: no source configured gives unknown", []input{
			{at: 50 * time.Second, kind: "sample", sources: none, want: Unknown}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := jsonRoundTrip(t, absentMachine(t).Snapshot())
			m, ok := RestoreMachine(DefaultConfig(), snap, restoreAt, maxAge)
			if !ok {
				t.Fatal("not restored")
			}
			for i, s := range tt.steps {
				now := restoreAt.Add(s.at)
				switch s.kind {
				case "sample":
					m.Sample(now, Sample{Private: s.private, Sources: s.sources})
				case "activity":
					m.Activity(now, s.activity)
				case "tick":
					m.Tick(now)
				}
				if got := m.Status().State; got != s.want {
					t.Fatalf("step %d (%s at restore+%v): %v, want %v", i, s.kind, s.at, got, s.want)
				}
			}
		})
	}
}

func TestRestoreMachine_HoldProgressAndGap(t *testing.T) {
	// Present, then 8 min of healthy empty samples: 2 min short of the
	// station hold, quiet past its hold. Snapshot, restart 3 min later.
	m := NewMachine(DefaultConfig(), t0)
	m.Sample(t0, Sample{Private: 1, Sources: allUp})
	for at := 10 * minute; at <= 18*minute; at += minute {
		m.Sample(t0.Add(at), Sample{Sources: allUp})
	}
	snap := jsonRoundTrip(t, m.Snapshot())
	if snap.ZeroFor != 8*minute || snap.QuietFor != 18*minute || snap.State != Present {
		t.Fatalf("snapshot %+v", snap)
	}
	restoreAt := t0.Add(21 * minute)
	r, ok := RestoreMachine(DefaultConfig(), snap, restoreAt, maxAge)
	if !ok {
		t.Fatal("not restored")
	}
	// The 3-min gap adds nothing: absent comes 2 healthy minutes after the
	// first sample, not at once.
	steps := []struct {
		at   time.Duration
		want State
	}{{0, Present}, {minute, Present}, {2 * minute, Absent}}
	for _, s := range steps {
		r.Sample(restoreAt.Add(s.at), Sample{Sources: allUp})
		if got := r.Status().State; got != s.want {
			t.Fatalf("restore+%v: %v, want %v", s.at, got, s.want)
		}
	}
	if !r.Status().Since.Equal(restoreAt.Add(2 * minute)) {
		t.Fatalf("since %v", r.Status().Since)
	}
}

func TestRestoreMachine_ResnapshotKeepsAge(t *testing.T) {
	snap := absentMachine(t).Snapshot()
	r, _ := RestoreMachine(DefaultConfig(), snap, snap.At.Add(minute), maxAge)
	r.Tick(snap.At.Add(2 * minute))
	if again := r.Snapshot(); !again.At.Equal(snap.At) {
		t.Fatalf("snapshot before any sample renewed At: %v, want %v", again.At, snap.At)
	}
	r.Sample(snap.At.Add(3*minute), Sample{Sources: allUp})
	if again := r.Snapshot(); !again.At.Equal(snap.At.Add(3 * minute)) {
		t.Fatalf("snapshot after a sample: At %v", again.At)
	}
}

func TestRestoreActivityFilter(t *testing.T) {
	const door = "shellyblu-door"
	closed := Observation{DeviceID: door, Component: "window:0", Event: "window.closed"}
	opened := Observation{DeviceID: door, Component: "window:0", Event: "window.opened"}
	inFalse := Observation{DeviceID: "shellyplus1-x", Component: "input:0", State: "false"}
	inTrue := Observation{DeviceID: "shellyplus1-x", Component: "input:0", State: "true"}

	f := NewActivityFilter([]string{door})
	f.Classify(closed)
	f.Classify(inFalse)
	snapAt := t0
	snap := jsonRoundTrip(t, f.Snapshot(snapAt))

	tests := []struct {
		name   string
		now    time.Time
		wantOK bool
		seq    []Observation
		want   []bool
	}{
		{"fresh: the next door change counts", snapAt.Add(time.Minute), true,
			[]Observation{opened}, []bool{true}},
		{"fresh: a re-report of the restored state does not", snapAt.Add(time.Minute), true,
			[]Observation{closed, opened}, []bool{false, true}},
		{"fresh: the next input change counts", snapAt.Add(time.Minute), true,
			[]Observation{inTrue}, []bool{true}},
		{"stale: back to baselines", snapAt.Add(maxAge + time.Second), false,
			[]Observation{opened, inTrue}, []bool{false, false}},
		{"future: back to baselines", snapAt.Add(-time.Second), false,
			[]Observation{opened}, []bool{false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, ok := RestoreActivityFilter([]string{door}, snap, tt.now, maxAge)
			if ok != tt.wantOK {
				t.Fatalf("ok %v, want %v", ok, tt.wantOK)
			}
			for i, o := range tt.seq {
				if _, got := r.Classify(o); got != tt.want[i] {
					t.Fatalf("obs %d %+v: %v, want %v", i, o, got, tt.want[i])
				}
			}
		})
	}
	// The snapshot is a copy: classifying after it does not change it.
	raw := f.Snapshot(snapAt)
	f.Classify(opened)
	if f.Snapshot(snapAt).Last[door+"/window:0"] != "window.opened" || raw.Last[door+"/window:0"] != "window.closed" {
		t.Fatal("snapshot aliases the filter's state")
	}
}
