package ui

import (
	"testing"
	"time"

	"github.com/asnowfix/home-automation/myhome/events"
)

func ev(ts int64, name string) events.Event {
	c := "switch:0"
	if name == "device.online" || name == "device.offline" {
		c = "mqtt"
	}
	return events.Event{Ts: float64(ts), Component: c, Event: name}
}

func summary(iv []HeaterInterval) []string {
	var s []string
	for _, i := range iv {
		s = append(s, i.State.String()+":"+i.Start.Format("4")+"-"+i.End.Format("4"))
	}
	return s
}

func same(t *testing.T, got []HeaterInterval, want ...string) {
	t.Helper()
	g := summary(got)
	if len(g) != len(want) {
		t.Fatalf("got %v want %v", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Fatalf("got %v want %v", g, want)
		}
	}
}

var t0 = time.Unix(6000, 0) // minute 40 of its hour, seconds 0

func at(min int) int64 { return t0.Add(time.Duration(min) * time.Minute).Unix() }

func TestIntervalsSeedEdge(t *testing.T) {
	// seed "off" before the window; normally-closed heater: onValue=false, so off = heating
	evs := []events.Event{ev(at(-30), "switch.off"), ev(at(10), "switch.on")}
	got := BuildHeaterIntervals(evs, t0, t0.Add(20*time.Minute), false, true)
	same(t, got, "comfort:40-50", "eco:50-0")
	if d := ComfortTotal(got); d != 10*time.Minute {
		t.Errorf("comfort total %v", d)
	}
}

func TestIntervalsOfflineGap(t *testing.T) {
	evs := []events.Event{ev(at(-5), "switch.on"), ev(at(5), "device.offline"), ev(at(15), "device.online")}
	got := BuildHeaterIntervals(evs, t0, t0.Add(20*time.Minute), true, true)
	if resumesAfterOffline {
		same(t, got, "comfort:40-45", "unknown:45-55", "comfort:55-0")
	} else {
		same(t, got, "comfort:40-45", "unknown:45-0")
	}
}

func TestIntervalsSwitchEdgeEndsOffline(t *testing.T) {
	evs := []events.Event{ev(at(-5), "switch.on"), ev(at(5), "device.offline"), ev(at(10), "switch.off")}
	same(t, BuildHeaterIntervals(evs, t0, t0.Add(20*time.Minute), true, true), "comfort:40-45", "unknown:45-50", "eco:50-0")
}

func TestIntervalsUnresolvedPolarity(t *testing.T) {
	evs := []events.Event{ev(at(1), "switch.on")}
	same(t, BuildHeaterIntervals(evs, t0, t0.Add(10*time.Minute), true, false), "unknown:40-50")
}

func TestIntervalsEmptyWindow(t *testing.T) {
	same(t, BuildHeaterIntervals(nil, t0, t0.Add(10*time.Minute), true, true), "unknown:40-50")
	// seed only: state persists across the whole window
	same(t, BuildHeaterIntervals([]events.Event{ev(at(-60), "switch.on")}, t0, t0.Add(10*time.Minute), true, true), "comfort:40-50")
	if BuildHeaterIntervals(nil, t0, t0, true, true) != nil {
		t.Error("zero-length window must give no intervals")
	}
}

func TestIntervalsUnknownBeforeFirstEdge(t *testing.T) {
	same(t, BuildHeaterIntervals([]events.Event{ev(at(5), "switch.off")}, t0, t0.Add(10*time.Minute), true, true), "unknown:40-45", "eco:45-50")
}
