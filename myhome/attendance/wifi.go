// Package attendance answers "is anybody home?" (#916, epic #941).
//
// This file is its first source: the Wi-Fi stations associated to the house's
// access points. Every poll, the collector reads each access point's station
// list and records, in events.db:
//
//   - for devices myhome knows (by MAC: Shelly devices and the like), when they
//     connect, disconnect or roam between access points;
//   - for the house, the number of stations, and of stations with a private
//     (locally administered) address, which is how phones appear.
//
// Addresses of devices myhome does not know are counted and then dropped: they
// are never logged, published or stored, so phones' private addresses stay
// private (owner rule, #941).
package attendance

import (
	"context"
	"encoding/json"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
)

// Events recorded by the collector.
const (
	ConnectedEvent       = "wifi.connected"        // a known device appeared on an access point
	DisconnectedEvent    = "wifi.disconnected"     // a known device left every access point
	RoamedEvent          = "wifi.roamed"           // a known device moved to another access point
	StationsChangedEvent = "wifi.stations_changed" // the house's station counts changed
	APDownEvent          = "wifi.ap_down"          // an access point stopped answering
	APUpEvent            = "wifi.ap_up"            // it answers again
)

// HouseDeviceID is the device id of house-level events (as occupancy uses).
const HouseDeviceID = "house"

// Component is the events.db component of every Wi-Fi event.
const Component = "wifi"

const (
	// keepLast is how many failed polls in a row an access point keeps its
	// last station list for. Measured on the NAS (2026-12-09): out of 1,570
	// polls, 2 failed, each alone; so a single failure says nothing.
	keepLast = 3
	// DefaultDisconnectAfter is how long a known device must have been missing
	// from every access point before it is recorded as disconnected. Battery
	// sensors leave the network for minutes between transmissions (measured on
	// the NAS, 2026-12-12: all gaps at most 5 min), which a poll count turned
	// into about 570 connected/disconnected events a day (#958).
	DefaultDisconnectAfter = 15 * time.Minute
	// indexRefresh is how often the MAC-to-device index is rebuilt.
	indexRefresh = 10 * time.Minute
)

// Station is one associated Wi-Fi station.
type Station struct {
	MAC    net.HardwareAddr
	Signal int // dBm; 0 when the source does not report it
}

// StationSource is one access point (or anything else that lists stations).
type StationSource interface {
	Name() string // stable, private-range address or name; appears in events
	Stations(ctx context.Context) ([]Station, error)
}

// DeviceIndex returns the MACs of the devices myhome knows, as
// lowercase colon-separated strings, mapped to their device ids.
type DeviceIndex func(ctx context.Context) (map[string]string, error)

// EventRecorder persists an event (the daemon adapts its events service).
type EventRecorder interface {
	RecordEvent(ctx context.Context, deviceID, component, event, severity, data string) error
}

// Event is one event to record.
type Event struct {
	DeviceID string
	Name     string
	Severity string
	Data     map[string]any
}

type apState struct {
	stations map[string]Station // last good list, by normalized MAC
	failures int                // consecutive failed polls
	down     bool               // failures > keepLast, ap_down recorded
	seen     bool               // at least one good poll
}

type knownState struct {
	ap           string    // access point it was last seen on
	missingSince time.Time // first good poll without it; zero while present
}

// Counts are the house-level station counts.
type Counts struct {
	Total   int `json:"total"`
	Private int `json:"private"`
	Known   int `json:"known"`
}

// WifiCollector polls the access points and turns their station lists into
// events. Poll is not safe for concurrent use; Run calls it from one goroutine.
type WifiCollector struct {
	log     logr.Logger
	sources []StationSource
	index   DeviceIndex
	rec     EventRecorder

	aps       map[string]*apState
	known     map[string]*knownState // by device id
	macs      map[string]string      // index snapshot
	indexedAt time.Time
	last      *Counts // counts of the last stations_changed; nil before the baseline
	lastDown  string  // access points not answering at that time, joined

	disconnectAfter time.Duration
}

// NewWifiCollector returns a collector over sources. index and rec may be nil
// (no known devices; nothing recorded).
func NewWifiCollector(log logr.Logger, sources []StationSource, index DeviceIndex, rec EventRecorder) *WifiCollector {
	c := &WifiCollector{log: log, sources: sources, index: index, rec: rec,
		aps: map[string]*apState{}, known: map[string]*knownState{},
		disconnectAfter: DefaultDisconnectAfter}
	for _, s := range sources {
		c.aps[s.Name()] = &apState{}
	}
	return c
}

// SetDisconnectAfter sets how long a known device must be missing from every
// access point before wifi.disconnected is recorded (attendance.disconnect_after).
// Zero or negative keeps the default. Call it before Run.
func (c *WifiCollector) SetDisconnectAfter(d time.Duration) {
	if d > 0 {
		c.disconnectAfter = d
	}
}

// Run polls every period until ctx is done.
func (c *WifiCollector) Run(ctx context.Context, period time.Duration) {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		c.record(ctx, c.Poll(ctx, time.Now()))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *WifiCollector) record(ctx context.Context, evs []Event) {
	for _, e := range evs {
		c.log.V(1).Info("Wi-Fi event", "device", e.DeviceID, "event", e.Name, "data", e.Data)
		if c.rec == nil {
			continue
		}
		b, err := json.Marshal(e.Data)
		if err != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := c.rec.RecordEvent(rctx, e.DeviceID, Component, e.Name, e.Severity, string(b)); err != nil {
			c.log.Error(err, "Failed to record Wi-Fi event", "event", e.Name)
		}
		cancel()
	}
}

// normalize returns the MAC as myhome stores it: lowercase, colon-separated.
func normalize(mac net.HardwareAddr) string { return mac.String() }

// private reports whether a MAC is locally administered, as phones' private
// Wi-Fi addresses are.
func private(mac net.HardwareAddr) bool { return len(mac) > 0 && mac[0]&0x02 != 0 }

// Poll reads every source once and returns the events of this round.
func (c *WifiCollector) Poll(ctx context.Context, now time.Time) []Event {
	var out []Event
	c.refreshIndex(ctx, now)

	for _, s := range c.sources {
		name := s.Name()
		ap := c.aps[name]
		list, err := s.Stations(ctx)
		if err != nil {
			ap.failures++
			if ap.failures > keepLast && !ap.down {
				ap.down = true
				c.log.Info("Access point not answering", "ap", name, "failures", ap.failures, "error", err.Error())
				out = append(out, Event{name, APDownEvent, "warn", map[string]any{"failures": ap.failures}})
			}
			continue
		}
		if ap.down {
			c.log.Info("Access point answering again", "ap", name)
			out = append(out, Event{name, APUpEvent, "info", map[string]any{"failures": ap.failures}})
		}
		ap.failures, ap.down, ap.seen = 0, false, true
		ap.stations = make(map[string]Station, len(list))
		for _, st := range list {
			ap.stations[normalize(st.MAC)] = st
		}
	}

	// Merge: one entry per MAC over all access points, on the strongest signal
	// (a phone roaming during the poll may be listed twice). Signal 0 means
	// unknown (SNMP sources): a known signal wins over it.
	type where struct {
		ap string
		st Station
	}
	merged := map[string]where{}
	byAP := map[string]Counts{}
	allUp := true
	for _, s := range c.sources {
		name := s.Name()
		ap := c.aps[name]
		if ap.down || !ap.seen {
			allUp = false
		}
		for mac, st := range ap.stations {
			if w, ok := merged[mac]; !ok || stronger(st.Signal, w.st.Signal) {
				merged[mac] = where{name, st}
			}
		}
	}

	var counts Counts
	seen := map[string]where{} // known device id -> where
	for mac, w := range merged {
		counts.Total++
		p := private(w.st.MAC)
		if p {
			counts.Private++
		}
		bc := byAP[w.ap]
		bc.Total++
		if p {
			bc.Private++
		}
		if id, ok := c.macs[mac]; ok {
			counts.Known++
			bc.Known++
			seen[id] = w
		}
		byAP[w.ap] = bc
	}

	baseline := c.last == nil
	for id, w := range seen {
		k, ok := c.known[id]
		switch {
		case !ok:
			c.known[id] = &knownState{ap: w.ap}
			if !baseline {
				out = append(out, Event{id, ConnectedEvent, "info", map[string]any{"ap": w.ap, "signal": w.st.Signal}})
			}
		case k.ap != w.ap:
			// Back from a gap, on another access point: the gap was never
			// recorded, so neither is the move.
			if k.missingSince.IsZero() {
				out = append(out, Event{id, RoamedEvent, "info", map[string]any{"from": k.ap, "to": w.ap, "signal": w.st.Signal}})
			}
			k.ap, k.missingSince = w.ap, time.Time{}
		default:
			k.missingSince = time.Time{}
		}
	}
	ids := make([]string, 0, len(c.known))
	for id := range c.known {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		k := c.known[id]
		// A device last seen on an access point that is not answering is
		// unknown, not gone: restart its gap when that access point answers.
		if ap := c.aps[k.ap]; ap != nil && (ap.down || ap.failures > 0) {
			k.missingSince = time.Time{}
			continue
		}
		if k.missingSince.IsZero() {
			k.missingSince = now
		}
		if now.Sub(k.missingSince) >= c.disconnectAfter {
			delete(c.known, id)
			out = append(out, Event{id, DisconnectedEvent, "info", map[string]any{"ap": k.ap}})
		}
	}

	// Recorded only when it matters for presence: the private-address count
	// (phones) or the set of access points not answering changed. Total, known
	// and per-access-point counts ride along in the data (#958).
	var down []string
	for _, s := range c.sources {
		if ap := c.aps[s.Name()]; ap.down || !ap.seen {
			down = append(down, s.Name())
		}
	}
	downKey := strings.Join(down, ",")
	if baseline || counts.Private != c.last.Private || downKey != c.lastDown {
		data := map[string]any{"total": counts.Total, "private": counts.Private, "known": counts.Known, "aps": byAP}
		if !allUp {
			data["down"] = down
		}
		if baseline {
			data["first"] = true
		}
		out = append(out, Event{HouseDeviceID, StationsChangedEvent, "info", data})
		c.last, c.lastDown = &counts, downKey
	}
	return out
}

// stronger reports whether signal a beats b, where 0 is unknown and loses
// to any measured signal.
func stronger(a, b int) bool {
	if a == 0 {
		return false
	}
	return b == 0 || a > b
}

func (c *WifiCollector) refreshIndex(ctx context.Context, now time.Time) {
	if c.index == nil || c.macs != nil && now.Sub(c.indexedAt) < indexRefresh {
		return
	}
	m, err := c.index(ctx)
	if err != nil {
		c.log.Error(err, "Failed to read the device index; keeping the previous one")
		if c.macs == nil {
			c.macs = map[string]string{}
		}
		return
	}
	c.macs, c.indexedAt = m, now
}
