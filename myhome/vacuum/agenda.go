package vacuum

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
)

// The vacuum agenda (#918, campaign #839): which rooms the robot cleans next.
// This file holds the selection and the service side of vacuum.agenda.*. The
// scheduler (#919) and its triggers (#959, attendance) are separate: they ask
// AgendaPlan for the next session and report back with AgendaCleaned and
// AgendaAttempted.

// resolveRoomFn turns a room id or name into the daemon room id; a variable so
// tests can run without the rooms service.
var resolveRoomFn = resolveRoom

// agendaRoom is one stored agenda room with what selection needs to know.
type agendaRoom struct {
	rec    agendaRoomRecord
	areas  int // usable (not stale) areas assigned to the room
	stale  int // stale areas assigned to the room
	median int
}

// planAgenda orders the agenda for now: the next session first, then the rest.
//
//   - A room with no usable area, or skipped, cannot be cleaned (reason in Skip).
//   - Usable daily rooms not cleaned on the date of now come first, in stored order.
//   - Usable rotation rooms follow by last successful clean, the oldest first (a
//     room never cleaned is the oldest), ties broken by stored order. The first
//     VacuumAgendaRotationRooms of them join the session.
//   - After the session: the other rotation rooms in that same order, the daily
//     rooms already cleaned today, and the rooms that cannot be cleaned.
func planAgenda(now time.Time, rooms []agendaRoom) []myhome.VacuumAgendaRoom {
	var due, rotation, doneToday, blocked []agendaRoom
	for _, r := range rooms {
		switch {
		case skipReason(now, r) != "":
			blocked = append(blocked, r)
		case r.rec.Cadence == myhome.VacuumCadenceDaily && cleanedToday(now, r.rec):
			doneToday = append(doneToday, r)
		case r.rec.Cadence == myhome.VacuumCadenceDaily:
			due = append(due, r)
		default:
			rotation = append(rotation, r)
		}
	}
	byPosition := func(rs []agendaRoom) {
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].rec.Position < rs[j].rec.Position })
	}
	byPosition(due)
	byPosition(doneToday)
	byPosition(blocked)
	byPosition(rotation) // the stable sort below then breaks ties on stored order
	sort.SliceStable(rotation, func(i, j int) bool {
		a, b := rotation[i].rec.LastCleanedAt, rotation[j].rec.LastCleanedAt
		if a.Valid != b.Valid {
			return !a.Valid // never cleaned first
		}
		return a.Valid && a.Time.Before(b.Time)
	})

	var out []myhome.VacuumAgendaRoom
	add := func(r agendaRoom, order int) {
		out = append(out, agendaView(now, r, order))
	}
	order := 0
	for _, r := range due {
		order++
		add(r, order)
	}
	for i, r := range rotation {
		if i < myhome.VacuumAgendaRotationRooms {
			order++
			add(r, order)
		} else {
			add(r, 0)
		}
	}
	for _, r := range doneToday {
		add(r, 0)
	}
	for _, r := range blocked {
		add(r, 0)
	}
	return out
}

// skipReason is why the room cannot be cleaned now, or "".
func skipReason(now time.Time, r agendaRoom) string {
	switch {
	case r.areas == 0 && r.stale > 0:
		return myhome.VacuumSkipStaleArea
	case r.areas == 0:
		return myhome.VacuumSkipNoArea
	case r.rec.SkippedUntil.Valid && r.rec.SkippedUntil.Time.After(now):
		return myhome.VacuumSkipSkipped
	}
	return ""
}

// cleanedToday reports whether the last successful clean falls on the calendar
// date of now, in now's location.
func cleanedToday(now time.Time, rec agendaRoomRecord) bool {
	if !rec.LastCleanedAt.Valid {
		return false
	}
	y, m, d := rec.LastCleanedAt.Time.In(now.Location()).Date()
	ny, nm, nd := now.Date()
	return y == ny && m == nm && d == nd
}

func agendaView(now time.Time, r agendaRoom, order int) myhome.VacuumAgendaRoom {
	v := myhome.VacuumAgendaRoom{
		RoomID: r.rec.RoomID, Cadence: r.rec.Cadence, Position: r.rec.Position,
		InSession: order > 0, Order: order, Skip: skipReason(now, r), Areas: r.areas,
		MedianMinutes: r.median, LastAttemptOutcome: r.rec.LastAttemptOutcome,
	}
	if r.rec.SkippedUntil.Valid && r.rec.SkippedUntil.Time.After(now) {
		t := r.rec.SkippedUntil.Time
		v.SkippedUntil = &t
	}
	if r.rec.LastCleanedAt.Valid {
		t := r.rec.LastCleanedAt.Time
		v.LastCleanedAt = &t
	}
	if r.rec.LastAttemptAt.Valid {
		t := r.rec.LastAttemptAt.Time
		v.LastAttemptAt = &t
	}
	return v
}

func (s *Service) clock() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// agendaRooms loads the stored agenda with the area counts of each room.
func (s *Service) agendaRooms(r *robot) ([]agendaRoom, error) {
	recs, err := s.store.agendaRooms(r.rec.BLID)
	if err != nil {
		return nil, err
	}
	known, err := s.regions(r)
	if err != nil {
		return nil, err
	}
	usable, stale := map[string]int{}, map[string]int{}
	for _, reg := range known {
		if reg.RoomID == "" {
			continue
		}
		if reg.Stale {
			stale[reg.RoomID]++
		} else {
			usable[reg.RoomID]++
		}
	}
	out := make([]agendaRoom, 0, len(recs))
	for _, rec := range recs {
		med, err := s.store.medianMinutes(r.rec.BLID, rec.RoomID)
		if err != nil {
			return nil, err
		}
		out = append(out, agendaRoom{rec: rec, areas: usable[rec.RoomID], stale: stale[rec.RoomID], median: med})
	}
	return out, nil
}

// AgendaPlan returns the agenda as of now: the next session's rooms first. The
// scheduler (#919) takes its rooms from the entries with InSession, in order.
func (s *Service) AgendaPlan(sel string, now time.Time) (*myhome.VacuumAgendaResult, error) {
	r, err := s.pick(sel)
	if err != nil {
		return nil, err
	}
	return s.agendaPlan(r, now)
}

func (s *Service) agendaPlan(r *robot, now time.Time) (*myhome.VacuumAgendaResult, error) {
	rooms, err := s.agendaRooms(r)
	if err != nil {
		return nil, err
	}
	enabled, err := s.store.agendaEnabled(r.rec.BLID)
	if err != nil {
		return nil, err
	}
	res := &myhome.VacuumAgendaResult{Enabled: enabled, Rooms: planAgenda(now, rooms)}
	if res.Rooms == nil {
		res.Rooms = []myhome.VacuumAgendaRoom{}
	}
	return res, nil
}

// AgendaGet is vacuum.agenda.get.
func (s *Service) AgendaGet(sel string) (*myhome.VacuumAgendaResult, error) {
	return s.AgendaPlan(sel, s.clock())
}

// AgendaSet is vacuum.agenda.set: it replaces the agenda.
func (s *Service) AgendaSet(ctx context.Context, p *myhome.VacuumAgendaSetParams) (*myhome.VacuumAgendaResult, error) {
	r, err := s.pick(p.Robot)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	recs := make([]agendaRoomRecord, 0, len(p.Rooms))
	for _, spec := range p.Rooms {
		ref := strings.TrimSpace(spec.Room)
		if ref == "" {
			return nil, fmt.Errorf("agenda room is blank")
		}
		cadence := spec.Cadence
		if cadence == "" {
			cadence = myhome.VacuumCadenceRotation
		}
		if cadence != myhome.VacuumCadenceDaily && cadence != myhome.VacuumCadenceRotation {
			return nil, fmt.Errorf("room %q: unknown cadence %q (want daily or rotation)", ref, spec.Cadence)
		}
		id, err := resolveRoomFn(ctx, ref)
		if err != nil {
			return nil, err
		}
		if seen[id] {
			return nil, fmt.Errorf("room %q is listed twice", id)
		}
		seen[id] = true
		recs = append(recs, agendaRoomRecord{RoomID: id, Cadence: cadence})
	}
	if err := s.store.setAgenda(r.rec.BLID, recs); err != nil {
		return nil, err
	}
	return s.agendaPlan(r, s.clock())
}

// defaultSkip is how long vacuum.agenda.skip skips a room when no end is given.
const defaultSkip = 24 * time.Hour

// AgendaSkip is vacuum.agenda.skip.
func (s *Service) AgendaSkip(ctx context.Context, p *myhome.VacuumAgendaSkipParams) (*myhome.VacuumAgendaResult, error) {
	r, err := s.pick(p.Robot)
	if err != nil {
		return nil, err
	}
	id, err := s.agendaRoomID(ctx, r, p.Room)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	var until time.Time
	if !p.Clear {
		until = p.Until
		if until.IsZero() {
			until = now.Add(defaultSkip)
		}
		if !until.After(now) {
			return nil, fmt.Errorf("skip end %s is not in the future", until.Format(time.RFC3339))
		}
	}
	if _, err := s.store.skipAgendaRoom(r.rec.BLID, id, until); err != nil {
		return nil, err
	}
	return s.agendaPlan(r, now)
}

// agendaRoomID finds ref in the agenda: an exact room id first, else the room
// service resolves a name. It errors when the room is not in the agenda.
func (s *Service) agendaRoomID(ctx context.Context, r *robot, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", fmt.Errorf("room is blank")
	}
	recs, err := s.store.agendaRooms(r.rec.BLID)
	if err != nil {
		return "", err
	}
	for _, rec := range recs {
		if rec.RoomID == ref {
			return ref, nil
		}
	}
	id, err := resolveRoomFn(ctx, ref)
	if err != nil {
		return "", err
	}
	for _, rec := range recs {
		if rec.RoomID == id {
			return id, nil
		}
	}
	return "", fmt.Errorf("room %q is not in the agenda (see `myhome ctl vacuum agenda`)", ref)
}

// AgendaEnable is vacuum.agenda.enable.
func (s *Service) AgendaEnable(p *myhome.VacuumAgendaEnableParams) (*myhome.VacuumAgendaResult, error) {
	r, err := s.pick(p.Robot)
	if err != nil {
		return nil, err
	}
	if err := s.store.setAgendaEnabled(r.rec.BLID, p.Enabled); err != nil {
		return nil, err
	}
	return s.agendaPlan(r, s.clock())
}

// AgendaCleaned records that an agenda room was cleaned successfully at the
// given time (the mission ended done). minutes is the robot's cleaning time
// when the mission cleaned that room alone, else 0. A room outside the agenda
// is ignored. The scheduler (#919) calls it; so does the mission tracker for
// every mission that ends done (creditMission).
func (s *Service) AgendaCleaned(sel, roomID string, at time.Time, minutes int) error {
	r, err := s.pick(sel)
	if err != nil {
		return err
	}
	return s.agendaCleaned(r, roomID, at, minutes)
}

func (s *Service) agendaCleaned(r *robot, roomID string, at time.Time, minutes int) error {
	var m *int
	if minutes > 0 {
		m = &minutes
	}
	_, err := s.store.markCleaned(r.rec.BLID, roomID, at, m)
	return err
}

// AgendaAttempted records that a mission for an agenda room did not complete:
// "interrupted" (someone came home), "aborted", "stuck", "stopped", "closed_door"...
// It never updates the room's last successful clean.
func (s *Service) AgendaAttempted(sel, roomID string, at time.Time, outcome string) error {
	r, err := s.pick(sel)
	if err != nil {
		return err
	}
	_, err = s.store.markAttempt(r.rec.BLID, roomID, at, outcome)
	return err
}

// creditMission credits the agenda rooms a mission that ended done cleaned. It
// is fed from the mission tracker's end event, whoever started the mission. Any
// other outcome credits nothing (#918, owner Q6). A room counts when every one
// of its usable areas was among the mission's regions; a whole-home clean (no
// regions) credits every agenda room that has a usable area. The mission's
// minutes go to a room only when it was the single room cleaned.
func (s *Service) creditMission(r *robot, data map[string]any) {
	if data["outcome"] != OutcomeDone {
		return
	}
	regions, _ := data["regions"].([]string)
	mapID, _ := data["map_id"].(string)
	minutes, _ := data["mission_minutes"].(int)
	rooms, err := s.store.agendaRooms(r.rec.BLID)
	if err != nil || len(rooms) == 0 {
		if err != nil {
			s.log.Error(err, "Failed to read the agenda to credit a mission")
		}
		return
	}
	known, err := s.regions(r)
	if err != nil {
		s.log.Error(err, "Failed to read the regions to credit a mission")
		return
	}
	cleaned := map[string]bool{}
	for _, id := range regions {
		cleaned[id] = true
	}
	areas := map[string][]myhome.VacuumRegion{} // usable areas per room
	for _, reg := range known {
		if reg.RoomID != "" && !reg.Stale {
			areas[reg.RoomID] = append(areas[reg.RoomID], reg)
		}
	}
	var credited []string
	for _, rec := range rooms {
		as := areas[rec.RoomID]
		if len(as) == 0 {
			continue
		}
		ok := true
		if regions != nil {
			for _, a := range as {
				if a.MapID != mapID || !cleaned[a.ID] {
					ok = false
					break
				}
			}
		}
		if ok {
			credited = append(credited, rec.RoomID)
		}
	}
	now := s.clock()
	for _, id := range credited {
		m := 0
		// Alone: the mission's regions are exactly this room's areas.
		if regions != nil && len(credited) == 1 && len(regions) == len(areas[id]) {
			m = minutes
		}
		if err := s.agendaCleaned(r, id, now, m); err != nil {
			s.log.Error(err, "Failed to record a room clean", "room", id)
		}
	}
	if len(credited) > 0 {
		s.log.Info("Agenda: rooms cleaned", "rooms", credited)
	}
}
