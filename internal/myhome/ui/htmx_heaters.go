package ui

import (
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	sswitchsvc "github.com/asnowfix/home-automation/internal/myhome/shelly/sswitch"
	"github.com/asnowfix/home-automation/myhome/events"
)

// heatersNow is the clock of the heater timeline, replaced in tests.
var heatersNow = time.Now

const (
	tlWidth    = 1000
	tlLabelW   = 240 // lane label column
	tlPlotX0   = 250
	tlPlotX1   = 850
	tlLaneH    = 24
	tlLaneGap  = 10
	tlAxisH    = 28
	tlTotalX   = 860
	tlMaxLanes = 64
)

type tlSegment struct {
	X, W  float64
	Y     int
	Fill  string
	Title string
}

type tlLane struct {
	Y        int
	Name     string
	Room     string
	Total    string
	Segments []tlSegment
}

type tlTick struct {
	X     float64
	Label string
}

type heatersView struct {
	Range    string
	Message  string // set instead of lanes when there is nothing to draw
	Lanes    []tlLane
	Ticks    []tlTick
	NowX     float64
	Height   int
	Width    int
	PlotX0   int
	PlotX1   int
	TotalX   int
	LabelX   int
	AxisH    int
	LaneH    int
	From, To string
}

var heatersTmpl = template.Must(template.New("heaters").Parse(`<div id="heaters-timeline" data-heaters-timeline data-range="{{.Range}}">
<div class="mh-sec-head">
  <h3 class="title is-5">Heater timeline</h3>
  <a class="button is-small{{if eq .Range "24h"}} is-primary{{end}}" hx-get="/htmx/heaters?range=24h" hx-target="#heaters-timeline" hx-swap="outerHTML">24 h</a>
  <a class="button is-small{{if eq .Range "7d"}} is-primary{{end}}" hx-get="/htmx/heaters?range=7d" hx-target="#heaters-timeline" hx-swap="outerHTML">7 d</a>
</div>
{{if .Message}}<p class="has-text-grey" data-heaters-message>{{.Message}}</p>{{else}}
<svg role="img" aria-label="Heater comfort and eco timeline, last {{.Range}}" viewBox="0 0 {{.Width}} {{.Height}}" width="100%" xmlns="http://www.w3.org/2000/svg" font-family="sans-serif" font-size="12">
<defs><pattern id="tl-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="6" height="6" fill="#303235"/><line x1="0" y1="0" x2="0" y2="6" stroke="#8a8d93" stroke-width="2"/></pattern></defs>
{{range .Ticks}}<line x1="{{.X}}" y1="{{$.AxisH}}" x2="{{.X}}" y2="{{$.Height}}" stroke="#3a3c40" stroke-width="1"/><text x="{{.X}}" y="16" text-anchor="middle" fill="#a1a2a2">{{.Label}}</text>
{{end}}{{range .Lanes}}<g data-lane>
<text x="{{$.LabelX}}" y="{{.Y}}" dy="16" text-anchor="end" fill="#eaeaea">{{.Name}}<tspan fill="#a1a2a2"> · {{.Room}}</tspan></text>
{{range .Segments}}<rect x="{{.X}}" y="{{.Y}}" width="{{.W}}" height="{{$.LaneH}}" fill="{{.Fill}}"><title>{{.Title}}</title></rect>
{{end}}<text x="{{$.TotalX}}" y="{{.Y}}" dy="16" fill="#eaeaea">comfort {{.Total}}</text>
</g>
{{end}}<line x1="{{.NowX}}" y1="{{.AxisH}}" x2="{{.NowX}}" y2="{{.Height}}" stroke="#2491ff" stroke-width="2"/><text x="{{.NowX}}" y="26" text-anchor="middle" fill="#2491ff">now</text>
</svg>
<p class="is-size-7 has-text-grey">Comfort = relay heating. Eco = not heating. Hatched = unknown (offline, no edge seen yet, or polarity not resolved). Times are local.</p>
{{end}}</div>`))

func fmtDur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d h %02d", m/60, m%60)
}

// heaterTicks returns local-time axis ticks: every 3 local hours for 24 h, every local midnight for 7 d.
func heaterTicks(from, to time.Time, week bool, x func(time.Time) float64) []tlTick {
	var out []tlTick
	loc := from.In(time.Local)
	t := time.Date(loc.Year(), loc.Month(), loc.Day(), loc.Hour(), 0, 0, 0, time.Local)
	for ; t.Before(to); t = t.Add(time.Hour) {
		if t.Before(from) {
			continue
		}
		if week {
			if t.Hour() == 0 {
				out = append(out, tlTick{x(t), t.Format("Mon 2")})
			}
		} else if t.Hour()%3 == 0 {
			out = append(out, tlTick{x(t), fmt.Sprintf("%dh", t.Hour())})
		}
	}
	return out
}

// Heaters renders GET /htmx/heaters?range=24h|7d: one SVG lane per heater built
// from events.db and the cached polarity. It never calls a device (#732, Rule 3).
func (h *HTMXHandler) Heaters(w http.ResponseWriter, r *http.Request) {
	rng := r.URL.Query().Get("range")
	var span time.Duration
	switch rng {
	case "", "24h":
		rng, span = "24h", 24*time.Hour
	case "7d":
		span = 7 * 24 * time.Hour
	default:
		http.Error(w, "range must be 24h or 7d", http.StatusBadRequest)
		return
	}
	to := heatersNow()
	from := to.Add(-span)
	v := heatersView{Range: rng, Width: tlWidth, PlotX0: tlPlotX0, PlotX1: tlPlotX1, TotalX: tlTotalX, LabelX: tlLabelW, AxisH: tlAxisH, LaneH: tlLaneH}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	render := func() {
		if err := heatersTmpl.Execute(w, v); err != nil {
			h.log.Error(err, "failed to render heater timeline")
		}
	}
	if h.eventsSvc == nil {
		v.Message = "The event log is not enabled on this daemon."
		render()
		return
	}
	devs, err := h.db.GetAllDevices(h.ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rooms := map[string]string{}
	if mh, err := myhome.Methods(myhome.TemperatureList); err == nil {
		if res, err := mh.ActionE(h.ctx, mh.Signature.NewParams()); err == nil {
			if rl, ok := res.(*myhome.TemperatureRoomList); ok {
				for id, rc := range *rl {
					rooms[id] = rc.Name
				}
			}
		}
	}
	var heaters []*myhome.Device
	for _, d := range devs {
		if hasHeaterScript(d) {
			heaters = append(heaters, d)
		}
	}
	if len(heaters) == 0 {
		v.Message = "No heater found."
		render()
		return
	}
	if len(heaters) > tlMaxLanes {
		heaters = heaters[:tlMaxLanes]
	}
	sort.Slice(heaters, func(i, j int) bool {
		ri, rj := rooms[heaters[i].RoomId], rooms[heaters[j].RoomId]
		if ri != rj {
			return strings.ToLower(ri) < strings.ToLower(rj)
		}
		return strings.ToLower(heaters[i].Name()) < strings.ToLower(heaters[j].Name())
	})
	ids := make([]string, len(heaters))
	for i, d := range heaters {
		ids[i] = d.Id()
	}
	evs, err := h.eventsSvc.Store().SwitchTimeline(h.ctx, ids, from, to)
	if err != nil {
		h.log.Error(err, "heater timeline: events query failed")
		http.Error(w, "events unavailable", http.StatusInternalServerError)
		return
	}
	byDev := map[string][]events.Event{}
	for _, e := range evs {
		byDev[e.DeviceID] = append(byDev[e.DeviceID], e)
	}

	plotW := float64(tlPlotX1 - tlPlotX0)
	x := func(t time.Time) float64 { return float64(tlPlotX0) + plotW*t.Sub(from).Seconds()/span.Seconds() }
	tf := "Mon 2 15:04"
	fills := map[HeaterState]string{HeaterComfort: "#e8590c", HeaterEco: "#bbdcf8", HeaterUnknown: "url(#tl-hatch)"}
	for i, d := range heaters {
		on, known := sswitchsvc.HeaterOnValueCached(d.Id())
		iv := BuildHeaterIntervals(byDev[d.Id()], from, to, on, known)
		room := rooms[d.RoomId]
		if room == "" {
			room = d.RoomId
		}
		if room == "" {
			room = "no room"
		}
		name := d.Name()
		if name == "" {
			name = d.Id()
		}
		lane := tlLane{Y: tlAxisH + i*(tlLaneH+tlLaneGap), Name: name, Room: room, Total: fmtDur(ComfortTotal(iv))}
		for _, s := range iv {
			x0, x1 := x(s.Start), x(s.End)
			lane.Segments = append(lane.Segments, tlSegment{Y: lane.Y, X: x0, W: x1 - x0, Fill: fills[s.State],
				Title: fmt.Sprintf("%s: %s to %s (%s)", s.State, s.Start.In(time.Local).Format(tf), s.End.In(time.Local).Format(tf), fmtDur(s.End.Sub(s.Start)))})
		}
		v.Lanes = append(v.Lanes, lane)
	}
	v.Height = tlAxisH + len(heaters)*(tlLaneH+tlLaneGap)
	v.NowX = x(to)
	v.Ticks = heaterTicks(from, to, rng == "7d", x)
	render()
}
