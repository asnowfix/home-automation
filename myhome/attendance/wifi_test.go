package attendance

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
)

type fakeSource struct {
	name string
	list []Station
	err  error
}

func (f *fakeSource) Name() string { return f.name }
func (f *fakeSource) Stations(context.Context) ([]Station, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func st(mac string, signal int) Station {
	m, err := net.ParseMAC(mac)
	if err != nil {
		panic(err)
	}
	return Station{MAC: m, Signal: signal}
}

const (
	shellyMAC = "54:32:04:00:00:01" // known to myhome
	phoneMAC  = "DA:00:00:00:00:01" // private (0xDA & 2)
	laptopMAC = "00:11:22:33:44:55" // global, unknown
)

func index(context.Context) (map[string]string, error) {
	return map[string]string{"54:32:04:00:00:01": "shelly-1"}, nil
}

func names(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.DeviceID+" "+e.Name)
	}
	return out
}

func find(evs []Event, name string) *Event {
	for i := range evs {
		if evs[i].Name == name {
			return &evs[i]
		}
	}
	return nil
}

func TestPoll_BaselineThenConnectRoamDisconnect(t *testing.T) {
	a := &fakeSource{name: "192.168.1.10"}
	b := &fakeSource{name: "192.168.1.11"}
	c := NewWifiCollector(logr.Discard(), []StationSource{a, b}, index, nil)
	ctx, now := context.Background(), time.Unix(0, 0)

	a.list = []Station{st(phoneMAC, -60)}
	evs := c.Poll(ctx, now)
	if len(evs) != 1 || evs[0].Name != StationsChangedEvent || evs[0].Data["first"] != true {
		t.Fatalf("baseline events = %v", names(evs))
	}

	a.list = []Station{st(phoneMAC, -60), st(shellyMAC, -70)}
	evs = c.Poll(ctx, now)
	if e := find(evs, ConnectedEvent); e == nil || e.DeviceID != "shelly-1" || e.Data["ap"] != a.name {
		t.Fatalf("connect events = %v", names(evs))
	}

	a.list, b.list = []Station{st(phoneMAC, -60)}, []Station{st(shellyMAC, -50)}
	evs = c.Poll(ctx, now)
	if e := find(evs, RoamedEvent); e == nil || e.Data["from"] != a.name || e.Data["to"] != b.name {
		t.Fatalf("roam events = %v", names(evs))
	}
	if find(evs, StationsChangedEvent) != nil {
		t.Errorf("counts did not change, yet stations_changed recorded: %v", names(evs))
	}

	b.list = nil
	if evs = c.Poll(ctx, now); find(evs, DisconnectedEvent) != nil {
		t.Fatalf("disconnected on the first missing poll: %v", names(evs))
	}
	evs = c.Poll(ctx, now.Add(DefaultDisconnectAfter))
	if e := find(evs, DisconnectedEvent); e == nil || e.DeviceID != "shelly-1" {
		t.Fatalf("disconnect events = %v", names(evs))
	}
}

func TestPoll_GapShorterThanDisconnectAfterIsSilent(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -60), st(shellyMAC, -50)}}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, index, nil)
	ctx, now := context.Background(), time.Unix(0, 0)
	c.Poll(ctx, now) // baseline

	a.list = []Station{st(phoneMAC, -60)}
	for _, m := range []int{1, 3, 5} {
		if evs := c.Poll(ctx, now.Add(time.Duration(m)*time.Minute)); len(evs) != 0 {
			t.Fatalf("minute %d: events %v, want none (known count alone is not recorded)", m, names(evs))
		}
	}
	a.list = []Station{st(phoneMAC, -60), st(shellyMAC, -50)}
	if evs := c.Poll(ctx, now.Add(6*time.Minute)); len(evs) != 0 {
		t.Fatalf("back after 5 min: events %v, want none", names(evs))
	}

	// The gap clock restarted: a later gap is measured from its own start.
	a.list = []Station{st(phoneMAC, -60)}
	c.Poll(ctx, now.Add(10*time.Minute))
	if evs := c.Poll(ctx, now.Add(10*time.Minute+DefaultDisconnectAfter-time.Minute)); find(evs, DisconnectedEvent) != nil {
		t.Fatalf("disconnected before disconnect_after: %v", names(evs))
	}
}

func TestPoll_GapOfDisconnectAfterThenReturn(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -60), st(shellyMAC, -50)}}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, index, nil)
	c.SetDisconnectAfter(10 * time.Minute)
	ctx, now := context.Background(), time.Unix(0, 0)
	c.Poll(ctx, now)

	a.list = []Station{st(phoneMAC, -60)}
	c.Poll(ctx, now.Add(time.Minute))
	evs := c.Poll(ctx, now.Add(11*time.Minute))
	if e := find(evs, DisconnectedEvent); e == nil || e.DeviceID != "shelly-1" {
		t.Fatalf("disconnect events = %v", names(evs))
	}
	if evs = c.Poll(ctx, now.Add(12*time.Minute)); find(evs, DisconnectedEvent) != nil {
		t.Fatalf("disconnected twice: %v", names(evs))
	}

	a.list = []Station{st(phoneMAC, -60), st(shellyMAC, -50)}
	evs = c.Poll(ctx, now.Add(13*time.Minute))
	if e := find(evs, ConnectedEvent); e == nil || e.DeviceID != "shelly-1" {
		t.Fatalf("connect events = %v", names(evs))
	}
}

func TestPoll_StationsChangedOnlyWhenItMatters(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -60)}}
	b := &fakeSource{name: "b"}
	c := NewWifiCollector(logr.Discard(), []StationSource{a, b}, index, nil)
	ctx, now := context.Background(), time.Unix(0, 0)
	c.Poll(ctx, now) // baseline

	// Total and known change, private does not: nothing recorded.
	a.list = []Station{st(phoneMAC, -60), st(laptopMAC, -40), st(shellyMAC, -50)}
	if evs := c.Poll(ctx, now); find(evs, StationsChangedEvent) != nil {
		t.Fatalf("total/known change alone recorded: %v", names(evs))
	}

	// Private count changes: recorded, with the other counts in the data.
	a.list = nil
	evs := c.Poll(ctx, now)
	e := find(evs, StationsChangedEvent)
	if e == nil || e.Data["private"] != 0 || e.Data["total"] != 0 {
		t.Fatalf("private change events = %v", names(evs))
	}

	// An access point going down is recorded once, and its return too.
	b.err = errors.New("timeout")
	for i := 0; i < keepLast; i++ {
		if evs = c.Poll(ctx, now); find(evs, StationsChangedEvent) != nil {
			t.Fatalf("recorded while keeping the last list: %v", names(evs))
		}
	}
	evs = c.Poll(ctx, now)
	if e = find(evs, StationsChangedEvent); e == nil || len(e.Data["down"].([]string)) != 1 {
		t.Fatalf("ap down events = %v", names(evs))
	}
	b.err = nil
	if e = find(c.Poll(ctx, now), StationsChangedEvent); e == nil {
		t.Fatal("access point back: stations_changed not recorded")
	}
}

func TestPoll_KnownDeviceAtBaselineIsSilent(t *testing.T) {
	a := &fakeSource{name: "ap", list: []Station{st(shellyMAC, -50)}}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, index, nil)
	evs := c.Poll(context.Background(), time.Unix(0, 0))
	if find(evs, ConnectedEvent) != nil {
		t.Fatalf("a restart must not record every device as connected: %v", names(evs))
	}
	if e := find(evs, StationsChangedEvent); e == nil || e.Data["known"] != 1 {
		t.Fatalf("baseline counts = %+v", evs)
	}
}

func TestPoll_CountsDedupeAndPrivate(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -70), st(laptopMAC, -40), st(shellyMAC, -60)}}
	b := &fakeSource{name: "b", list: []Station{st(phoneMAC, -50)}} // the phone, mid-roam
	c := NewWifiCollector(logr.Discard(), []StationSource{a, b}, index, nil)
	evs := c.Poll(context.Background(), time.Unix(0, 0))
	e := find(evs, StationsChangedEvent)
	if e == nil || e.Data["total"] != 3 || e.Data["private"] != 1 || e.Data["known"] != 1 {
		t.Fatalf("counts = %+v", e)
	}
	byAP := e.Data["aps"].(map[string]Counts)
	if byAP["b"].Private != 1 || byAP["a"].Private != 0 {
		t.Errorf("the phone must count once, on its strongest access point: %+v", byAP)
	}
}

func TestPoll_UnknownAddressesNeverRecorded(t *testing.T) {
	a := &fakeSource{name: "a"}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, index, nil)
	ctx, now := context.Background(), time.Unix(0, 0)
	var all []Event
	for _, list := range [][]Station{
		{st(phoneMAC, -60)},
		{st(phoneMAC, -60), st(laptopMAC, -40), st(shellyMAC, -50)},
		{},
		{},
	} {
		a.list = list
		all = append(all, c.Poll(ctx, now)...)
	}
	b, _ := json.Marshal(all)
	for _, mac := range []string{phoneMAC, laptopMAC} {
		for _, form := range []string{mac, strings.ToLower(mac)} {
			if strings.Contains(string(b), form) {
				t.Errorf("an unknown address was recorded: %s", form)
			}
		}
	}
}

func TestPoll_APFailuresKeepLastThenDown(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(shellyMAC, -50), st(phoneMAC, -60)}}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, index, nil)
	ctx, now := context.Background(), time.Unix(0, 0)
	c.Poll(ctx, now)
	// Every later poll is a minute apart and the outage outlasts
	// DefaultDisconnectAfter, so only the down-AP rule keeps the device.
	step := DefaultDisconnectAfter / 2

	a.err = errors.New("timeout")
	for i := 1; i <= keepLast; i++ {
		if evs := c.Poll(ctx, now.Add(1*step)); len(evs) != 0 {
			t.Fatalf("failure %d: events %v, want none (keep the last list)", i, names(evs))
		}
	}
	evs := c.Poll(ctx, now.Add(2*step))
	if e := find(evs, APDownEvent); e == nil || e.DeviceID != "a" || e.Severity != "warn" {
		t.Fatalf("down events = %v", names(evs))
	}
	if find(evs, DisconnectedEvent) != nil {
		t.Errorf("a device on a silent access point is unknown, not disconnected: %v", names(evs))
	}
	if evs = c.Poll(ctx, now.Add(3*step)); len(evs) != 0 {
		t.Errorf("ap_down recorded twice: %v", names(evs))
	}

	a.err = nil
	evs = c.Poll(ctx, now.Add(4*step))
	if find(evs, APUpEvent) == nil {
		t.Fatalf("up events = %v", names(evs))
	}
	if find(evs, DisconnectedEvent) != nil || find(evs, ConnectedEvent) != nil {
		t.Errorf("nothing changed on the access point: %v", names(evs))
	}
}

func TestPoll_DownAPReportedInCounts(t *testing.T) {
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -60)}}
	b := &fakeSource{name: "b", err: errors.New("refused")}
	c := NewWifiCollector(logr.Discard(), []StationSource{a, b}, nil, nil)
	evs := c.Poll(context.Background(), time.Unix(0, 0))
	e := find(evs, StationsChangedEvent)
	if e == nil {
		t.Fatal("no counts")
	}
	if down, _ := e.Data["down"].([]string); len(down) != 1 || down[0] != "b" {
		t.Errorf("down = %v, want [b] (never answered)", e.Data["down"])
	}
}

type recorder struct{ got []string }

func (r *recorder) RecordEvent(_ context.Context, deviceID, component, event, severity, data string) error {
	r.got = append(r.got, deviceID+"|"+component+"|"+event+"|"+severity+"|"+data)
	return nil
}

func TestRecord_UsesWifiComponent(t *testing.T) {
	rec := &recorder{}
	a := &fakeSource{name: "a", list: []Station{st(phoneMAC, -60)}}
	c := NewWifiCollector(logr.Discard(), []StationSource{a}, nil, rec)
	c.record(context.Background(), c.Poll(context.Background(), time.Unix(0, 0)))
	if len(rec.got) != 1 || !strings.HasPrefix(rec.got[0], "house|wifi|wifi.stations_changed|info|{") {
		t.Fatalf("recorded = %v", rec.got)
	}
}

// ubusAP answers just enough ubus for UbusSource.
func ubusAP(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params []any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		call := req.Params[1].(string) + "." + req.Params[2].(string)
		res := map[string]any{"jsonrpc": "2.0", "id": 1}
		switch call {
		case "session.login":
			res["result"] = []any{0, map[string]any{"ubus_rpc_session": "abcdef0123456789abcdef0123456789"}}
		case "iwinfo.devices":
			res["result"] = []any{0, map[string]any{"devices": []string{"wifi0", "ath0", "ath1"}}}
		case "iwinfo.assoclist":
			switch req.Params[3].(map[string]any)["device"] {
			case "ath0":
				res["result"] = []any{0, map[string]any{"results": []any{map[string]any{"mac": "DA:00:00:00:00:01", "signal": -61}}}}
			case "ath1":
				res["result"] = []any{0, map[string]any{"results": []any{map[string]any{"mac": "54:32:04:00:00:01", "signal": -48}}}}
			default:
				res["result"] = []any{0, map[string]any{"results": []any{}}}
			}
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestUbusSource_ListsEveryInterface(t *testing.T) {
	host := ubusAP(t)
	s := NewUbusSource(host, "root", "")
	got, err := s.Stations(context.Background())
	if err != nil {
		t.Fatalf("Stations: %v", err)
	}
	if len(got) != 2 || got[0].MAC.String() != "da:00:00:00:00:01" || got[1].Signal != -48 {
		t.Fatalf("Stations = %+v", got)
	}
	if s.Name() != host {
		t.Errorf("Name = %q", s.Name())
	}
}
