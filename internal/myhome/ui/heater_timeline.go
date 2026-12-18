package ui

import (
	"sort"
	"time"

	"github.com/asnowfix/home-automation/myhome/events"
)

// HeaterState is what a heater was doing during an interval.
type HeaterState int

const (
	HeaterUnknown HeaterState = iota // before the first known edge, offline, or polarity unresolved
	HeaterEco                        // relay not heating
	HeaterComfort                    // relay heating
)

func (s HeaterState) String() string {
	switch s {
	case HeaterComfort:
		return "comfort"
	case HeaterEco:
		return "eco"
	}
	return "unknown"
}

// HeaterInterval is a maximal run of one state in [Start, End).
type HeaterInterval struct {
	Start, End time.Time
	State      HeaterState
}

// resumesAfterOffline is the offline-gap rule, kept in one place so it can be
// changed in one line. true: when the device comes back (device.online or a
// switch edge), the lane resumes the relay state last seen before it went
// offline. false (the stricter rule): the lane stays unknown until the next
// switch edge. Pending the owner's decision (#956).
const resumesAfterOffline = true

// BuildHeaterIntervals turns one heater's events (as returned by
// events.Storage.SwitchTimeline, seeds included) into intervals covering
// [from, to) with no gaps. onValue is the relay output that means "heating";
// polarityKnown=false makes the whole window unknown. Pure: no clock, no device.
func BuildHeaterIntervals(evs []events.Event, from, to time.Time, onValue, polarityKnown bool) []HeaterInterval {
	if !to.After(from) {
		return nil
	}
	if !polarityKnown {
		return []HeaterInterval{{from, to, HeaterUnknown}}
	}
	sorted := append([]events.Event(nil), evs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Ts < sorted[j].Ts })

	relayKnown, relayOutput, online := false, false, true
	state := func() HeaterState {
		if !online || !relayKnown {
			return HeaterUnknown
		}
		if relayOutput == onValue {
			return HeaterComfort
		}
		return HeaterEco
	}
	apply := func(e events.Event) {
		switch e.Event {
		case "switch.on", "switch.off":
			if e.Component != "switch:0" {
				return
			}
			relayKnown, relayOutput, online = true, e.Event == "switch.on", true
		case "device.offline":
			online = false
		case "device.online":
			online = true
			if !resumesAfterOffline {
				relayKnown = false
			}
		}
	}

	var out []HeaterInterval
	cursor := from
	emit := func(end time.Time) {
		if !end.After(cursor) {
			return
		}
		st := state()
		if n := len(out); n > 0 && out[n-1].State == st {
			out[n-1].End = end
		} else {
			out = append(out, HeaterInterval{cursor, end, st})
		}
		cursor = end
	}
	for _, e := range sorted {
		ts := time.Unix(int64(e.Ts), 0)
		if !ts.Before(to) {
			break
		}
		if ts.After(cursor) {
			emit(ts)
		}
		apply(e)
	}
	emit(to)
	return out
}

// ComfortTotal sums the comfort time.
func ComfortTotal(iv []HeaterInterval) time.Duration {
	var d time.Duration
	for _, i := range iv {
		if i.State == HeaterComfort {
			d += i.End.Sub(i.Start)
		}
	}
	return d
}
