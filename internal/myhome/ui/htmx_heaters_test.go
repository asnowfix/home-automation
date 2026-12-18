package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/events"
	"github.com/asnowfix/home-automation/pkg/shelly/kvs"
	shellyapi "github.com/asnowfix/home-automation/pkg/shelly/shelly"
	"github.com/asnowfix/home-automation/pkg/shelly/types"
	"github.com/go-logr/logr"
)

func heaterDevice(t *testing.T, id, room string) *myhome.Device {
	d := switchDevice(t, id, false)
	d.Config.Script1 = &shellyapi.ScriptInfo{Name: "heater.js"}
	d.RoomId = room
	return d
}

// The timeline renders from events.db and cached polarity only: with every
// device call hanging, there must be none, and the page must be fast.
func TestHeatersTimelineMakesNoDeviceCall(t *testing.T) {
	calls := unreachableDevices(t)
	registerRooms(t, myhome.TemperatureRoomList{"study": {RoomID: "study", Name: "Study Room", Kinds: []myhome.RoomKind{}}})

	known := heaterDevice(t, "shellyplus1-aabbccddee51", "study") // polarity cached: normally-closed true
	cold := heaterDevice(t, "shellyplus1-aabbccddee52", "")       // never resolved
	plain := switchDevice(t, "shellyplus1-aabbccddee53", false)   // not a heater: no lane

	fake := types.NewFakeDevice()
	fake.IdValue = known.Id()
	fake.SetResult(string(kvs.Get), &kvs.GetResponse{Value: "true"})
	if _, err := kvs.GetValue(context.Background(), logr.Discard(), types.ChannelDefault, fake, "normally-closed"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)
	old := heatersNow
	heatersNow = func() time.Time { return now }
	t.Cleanup(func() { heatersNow = old })

	store, err := events.NewStorage(logr.Discard(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	svc := events.NewService(logr.Discard(), store, nil, nil, 0)
	rec := func(dev, ev string, at time.Time) {
		if err := svc.Record(context.Background(), events.Event{Ts: float64(at.Unix()), DeviceID: dev, Component: "switch:0", Event: ev, Severity: "info"}); err != nil {
			t.Fatal(err)
		}
	}
	// normally-closed: output off = heating. Seed off 2 days ago, on 8:00-9:00 today.
	rec(known.Id(), "switch.off", now.Add(-48*time.Hour))
	rec(known.Id(), "switch.on", now.Add(-4*time.Hour))
	rec(known.Id(), "switch.off", now.Add(-3*time.Hour))
	rec(cold.Id(), "switch.off", now.Add(-4*time.Hour))

	h := newMux(renderCtx(), logr.Discard(), nil, fakeRegistry{devs: []*myhome.Device{known, cold, plain}}, nil, svc, "", nil, nil)
	start := time.Now()
	for _, rng := range []string{"24h", "7d"} {
		rec := get(h, "/htmx/heaters?range="+rng)
		if rec.Code != 200 {
			t.Fatalf("%s = %d", rng, rec.Code)
		}
		body := rec.Body.String()
		if n := strings.Count(body, "data-lane"); n != 2 {
			t.Errorf("%s: %d lanes, want 2 (heaters only)", rng, n)
		}
		if !strings.Contains(body, "Study Room") || !strings.Contains(body, "<svg") || !strings.Contains(body, "now") {
			t.Errorf("%s: missing room label, svg or now marker:\n%s", rng, body)
		}
		if !strings.Contains(body, "url(#tl-hatch)") {
			t.Errorf("%s: unresolved polarity must be hatched", rng)
		}
		if !strings.Contains(body, "<title>comfort") || !strings.Contains(body, "<title>eco") {
			t.Errorf("%s: want comfort and eco segments with titles", rng)
		}
		if rng == "24h" && !strings.Contains(body, "comfort 23 h 00") {
			t.Errorf("24h: want 20 h seeded + 3 h comfort = 23 h 00:\n%s", body)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("heater timeline made %d device call(s)", n)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v with unreachable devices", d)
	}
	if rec := get(h, "/htmx/heaters?range=3d"); rec.Code != 400 {
		t.Errorf("bad range = %d, want 400", rec.Code)
	}
}

func TestHeatersTimelineWithoutEventsService(t *testing.T) {
	h := newMux(renderCtx(), logr.Discard(), nil, fakeRegistry{}, nil, nil, "", nil, nil)
	rec := get(h, "/htmx/heaters")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data-heaters-message") {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}
