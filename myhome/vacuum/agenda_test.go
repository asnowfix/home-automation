package vacuum

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/jmoiron/sqlx"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/pkg/roomba"
)

// A made-up calendar: the tests never use the household's real schedule.
var agendaNow = time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)

func day(d int) sql.NullTime { return sql.NullTime{Time: agendaNow.AddDate(0, 0, d), Valid: true} }

func room(pos int, id, cadence string, last sql.NullTime) agendaRoom {
	return agendaRoom{
		rec:   agendaRoomRecord{RoomID: id, Position: pos, Cadence: cadence, LastCleanedAt: last},
		areas: 1,
	}
}

func ids(rs []myhome.VacuumAgendaRoom) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.RoomID)
	}
	return strings.Join(s, ",")
}

func sessionIDs(rs []myhome.VacuumAgendaRoom) string {
	var s []string
	for _, r := range rs {
		if r.InSession {
			s = append(s, r.RoomID)
		}
	}
	return strings.Join(s, ",")
}

// The room cleaned longest ago goes first; the daily room leads the session.
func TestPlanLongestAgoFirst(t *testing.T) {
	rooms := []agendaRoom{
		room(1, "kitchen", myhome.VacuumCadenceDaily, day(-1)),
		room(2, "lounge", myhome.VacuumCadenceRotation, day(-3)),
		room(3, "bedroom", myhome.VacuumCadenceRotation, day(-9)),
		room(4, "office", myhome.VacuumCadenceRotation, day(-5)),
		room(5, "hall", myhome.VacuumCadenceRotation, day(-1)),
	}
	got := planAgenda(agendaNow, rooms)
	if want := "kitchen,bedroom,office,lounge,hall"; ids(got) != want {
		t.Errorf("order = %s, want %s", ids(got), want)
	}
	if want := "kitchen,bedroom,office"; sessionIDs(got) != want {
		t.Errorf("session = %s, want %s", sessionIDs(got), want)
	}
	if got[1].Order != 2 || got[3].InSession || got[3].Order != 0 {
		t.Errorf("session ranks wrong: %+v", got)
	}
}

// The kitchen is part of the session only when it was not cleaned today.
func TestPlanDailyDoneToday(t *testing.T) {
	rooms := []agendaRoom{
		room(1, "kitchen", myhome.VacuumCadenceDaily, sql.NullTime{Time: agendaNow.Add(-2 * time.Hour), Valid: true}),
		room(2, "lounge", myhome.VacuumCadenceRotation, day(-3)),
		room(3, "bedroom", myhome.VacuumCadenceRotation, day(-2)),
		room(4, "office", myhome.VacuumCadenceRotation, day(-1)),
	}
	got := planAgenda(agendaNow, rooms)
	if want := "lounge,bedroom"; sessionIDs(got) != want {
		t.Errorf("session = %s, want %s", sessionIDs(got), want)
	}
	if want := "lounge,bedroom,office,kitchen"; ids(got) != want {
		t.Errorf("order = %s, want %s (done-today daily rooms after the rotation)", ids(got), want)
	}
	// Yesterday late evening is not today.
	rooms[0].rec.LastCleanedAt = sql.NullTime{Time: agendaNow.Add(-13 * time.Hour), Valid: true}
	if want := "kitchen,lounge,bedroom"; sessionIDs(planAgenda(agendaNow, rooms)) != want {
		t.Errorf("session after midnight = %s, want %s", sessionIDs(planAgenda(agendaNow, rooms)), want)
	}
}

// Never-cleaned rooms are the oldest; ties break on the stored order.
func TestPlanTiesAndNeverCleaned(t *testing.T) {
	rooms := []agendaRoom{
		room(1, "a", myhome.VacuumCadenceRotation, day(-4)),
		room(2, "b", myhome.VacuumCadenceRotation, sql.NullTime{}),
		room(3, "c", myhome.VacuumCadenceRotation, day(-4)),
		room(4, "d", myhome.VacuumCadenceRotation, sql.NullTime{}),
	}
	if got, want := ids(planAgenda(agendaNow, rooms)), "b,d,a,c"; got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
	// The stored order, not the slice order, breaks the tie.
	rooms[0], rooms[3] = rooms[3], rooms[0]
	if got, want := ids(planAgenda(agendaNow, rooms)), "b,d,a,c"; got != want {
		t.Errorf("shuffled input: order = %s, want %s", got, want)
	}
}

// Rooms with no area, only stale areas, or skipped are reported and never in the session.
func TestPlanSkipsUnusableRooms(t *testing.T) {
	noArea := room(2, "garage", myhome.VacuumCadenceRotation, sql.NullTime{})
	noArea.areas = 0
	stale := room(3, "cellar", myhome.VacuumCadenceRotation, sql.NullTime{})
	stale.areas, stale.stale = 0, 2
	skipped := room(4, "office", myhome.VacuumCadenceRotation, sql.NullTime{})
	skipped.rec.SkippedUntil = sql.NullTime{Time: agendaNow.Add(time.Hour), Valid: true}
	expired := room(5, "hall", myhome.VacuumCadenceRotation, day(-1))
	expired.rec.SkippedUntil = sql.NullTime{Time: agendaNow.Add(-time.Hour), Valid: true}
	rooms := []agendaRoom{room(1, "lounge", myhome.VacuumCadenceRotation, day(-2)), noArea, stale, skipped, expired}

	got := planAgenda(agendaNow, rooms)
	if want := "lounge,hall,garage,cellar,office"; ids(got) != want {
		t.Fatalf("order = %s, want %s", ids(got), want)
	}
	reasons := map[string]string{}
	for _, r := range got {
		reasons[r.RoomID] = r.Skip
	}
	for id, want := range map[string]string{
		"lounge": "", "hall": "", "garage": myhome.VacuumSkipNoArea,
		"cellar": myhome.VacuumSkipStaleArea, "office": myhome.VacuumSkipSkipped,
	} {
		if reasons[id] != want {
			t.Errorf("%s skip = %q, want %q", id, reasons[id], want)
		}
	}
	if want := "lounge,hall"; sessionIDs(got) != want {
		t.Errorf("session = %s, want %s", sessionIDs(got), want)
	}
	if got[4].SkippedUntil == nil {
		t.Error("an active skip must report its end")
	}
}

// agendaHarness is a started service with agendaNow as its clock, three rooms
// known to the rooms service and one area assigned to each of them.
func agendaHarness(t *testing.T) *harness {
	t.Helper()
	fakeRooms(t, "kitchen", "lounge", "bedroom", "office")
	h := newHarness(t, fakeFinder{info: roomba.Info{BLID: blid, IP: "192.0.2.50"}},
		Config{BLID: blid, Password: "pw"}, &robotRecord{BLID: blid, Name: "Test", Host: "192.0.2.50"},
		func(s *Service) { s.nowFn = func() time.Time { return agendaNow } })
	for i, room := range []string{"kitchen", "lounge", "bedroom"} {
		id := string(rune('1' + i))
		if err := h.store.learnRegion(regionRecord{BLID: blid, MapID: "m1", MapVersion: "v1", RegionID: id, RegionType: "rid"}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.assignRegion(blid, "m1", id, room); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func setAgenda(t *testing.T, h *harness, specs ...myhome.VacuumAgendaRoomSpec) *myhome.VacuumAgendaResult {
	t.Helper()
	res, err := h.svc.AgendaSet(context.Background(), &myhome.VacuumAgendaSetParams{Rooms: specs})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func spec(room, cadence string) myhome.VacuumAgendaRoomSpec {
	return myhome.VacuumAgendaRoomSpec{Room: room, Cadence: cadence}
}

func TestAgendaSetGet(t *testing.T) {
	h := agendaHarness(t)
	res := setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""), spec("bedroom", "rotation"), spec("office", "rotation"))
	if res.Enabled {
		t.Error("the automation must be off until enabled")
	}
	// office has no area: reported, last.
	if want := "kitchen,lounge,bedroom,office"; ids(res.Rooms) != want {
		t.Errorf("order = %s, want %s", ids(res.Rooms), want)
	}
	if res.Rooms[3].Skip != myhome.VacuumSkipNoArea || res.Rooms[0].Cadence != "daily" || res.Rooms[1].Cadence != "rotation" {
		t.Errorf("rooms = %+v", res.Rooms)
	}
	if want := "kitchen,lounge,bedroom"; sessionIDs(res.Rooms) != want {
		t.Errorf("session = %s, want %s", sessionIDs(res.Rooms), want)
	}
	got, err := h.svc.AgendaGet("")
	if err != nil || ids(got.Rooms) != ids(res.Rooms) {
		t.Errorf("get = %+v, %v", got, err)
	}
}

func TestAgendaSetValidates(t *testing.T) {
	h := agendaHarness(t)
	ctx := context.Background()
	for name, specs := range map[string][]myhome.VacuumAgendaRoomSpec{
		"blank":     {spec("  ", "")},
		"cadence":   {spec("lounge", "weekly")},
		"unknown":   {spec("attic", "")},
		"duplicate": {spec("lounge", ""), spec("lounge", "daily")},
	} {
		if _, err := h.svc.AgendaSet(ctx, &myhome.VacuumAgendaSetParams{Rooms: specs}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	res, err := h.svc.AgendaGet("")
	if err != nil || len(res.Rooms) != 0 {
		t.Errorf("a refused set must change nothing: %+v, %v", res, err)
	}
}

// Re-setting the agenda keeps the last clean of the rooms that stay.
func TestAgendaSetKeepsLastClean(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""), spec("bedroom", ""))
	at := agendaNow.Add(-48 * time.Hour)
	if err := h.svc.AgendaCleaned("", "lounge", at, 20); err != nil {
		t.Fatal(err)
	}
	res := setAgenda(t, h, spec("bedroom", ""), spec("lounge", "daily"))
	if want := "lounge,bedroom"; ids(res.Rooms) != want {
		t.Fatalf("order = %s, want %s", ids(res.Rooms), want)
	}
	if l := res.Rooms[0]; l.LastCleanedAt == nil || !l.LastCleanedAt.Equal(at) || l.Cadence != "daily" {
		t.Errorf("lounge = %+v", l)
	}
}

func TestAgendaSkip(t *testing.T) {
	h := agendaHarness(t)
	ctx := context.Background()
	setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""), spec("bedroom", ""))

	res, err := h.svc.AgendaSkip(ctx, &myhome.VacuumAgendaSkipParams{Room: "lounge"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "kitchen,bedroom,lounge"; ids(res.Rooms) != want {
		t.Errorf("order = %s, want %s", ids(res.Rooms), want)
	}
	l := res.Rooms[2]
	if l.Skip != myhome.VacuumSkipSkipped || l.SkippedUntil == nil || !l.SkippedUntil.Equal(agendaNow.Add(24*time.Hour)) {
		t.Errorf("lounge = %+v (default skip is 24 hours)", l)
	}
	res, err = h.svc.AgendaSkip(ctx, &myhome.VacuumAgendaSkipParams{Room: "lounge", Clear: true})
	if err != nil || res.Rooms[1].RoomID != "lounge" || res.Rooms[1].Skip != "" {
		t.Errorf("clear: %+v, %v", res, err)
	}
	if _, err := h.svc.AgendaSkip(ctx, &myhome.VacuumAgendaSkipParams{Room: "lounge", Until: agendaNow.Add(-time.Hour)}); err == nil {
		t.Error("an end in the past must be refused")
	}
	if _, err := h.svc.AgendaSkip(ctx, &myhome.VacuumAgendaSkipParams{Room: "office"}); err == nil {
		t.Error("a room outside the agenda must be refused")
	}
}

func TestAgendaEnable(t *testing.T) {
	h := agendaHarness(t)
	res, err := h.svc.AgendaEnable(&myhome.VacuumAgendaEnableParams{Enabled: true})
	if err != nil || !res.Enabled {
		t.Fatalf("enable = %+v, %v", res, err)
	}
	res, err = h.svc.AgendaEnable(&myhome.VacuumAgendaEnableParams{Enabled: false})
	if err != nil || res.Enabled {
		t.Fatalf("disable = %+v, %v", res, err)
	}
}

func lastClean(t *testing.T, h *harness, room string) *time.Time {
	t.Helper()
	res, err := h.svc.AgendaGet("")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Rooms {
		if r.RoomID == room {
			return r.LastCleanedAt
		}
	}
	t.Fatalf("room %s not in the agenda", room)
	return nil
}

func endDone(regions []string, minutes int, outcome string) map[string]any {
	d := map[string]any{"outcome": outcome, "mission_minutes": minutes}
	if regions != nil {
		d["regions"], d["map_id"] = regions, "m1"
	}
	return d
}

// Only a mission that ended done updates the last clean.
func TestMissionCreditsOnlyDone(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""))
	r, _ := h.svc.pick("")
	for _, outcome := range []string{OutcomeAborted, OutcomeStuck, OutcomeStopped, "interrupted"} {
		h.svc.recordTracked(r, []trackedEvent{{MissionEndedEvent, "info", endDone([]string{"1"}, 12, outcome)}})
	}
	if lastClean(t, h, "kitchen") != nil {
		t.Fatal("a mission that did not complete must not update the last clean")
	}
	h.svc.recordTracked(r, []trackedEvent{{MissionEndedEvent, "info", endDone([]string{"1"}, 12, OutcomeDone)}})
	if got := lastClean(t, h, "kitchen"); got == nil || !got.Equal(agendaNow) {
		t.Errorf("kitchen last clean = %v, want %v", got, agendaNow)
	}
	if lastClean(t, h, "lounge") != nil {
		t.Error("a room that was not cleaned must not be credited")
	}
	res, _ := h.svc.AgendaGet("")
	if res.Rooms[0].RoomID != "lounge" || res.Rooms[1].MedianMinutes != 12 {
		t.Errorf("after the kitchen is cleaned: %+v", res.Rooms)
	}
}

// A whole-home mission credits every agenda room that has an area; a room
// whose areas were only partly cleaned is not credited; minutes go to a room
// only when it was alone.
func TestMissionCreditRules(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""), spec("bedroom", ""), spec("office", ""))
	// A second area for the lounge.
	if err := h.store.learnRegion(regionRecord{BLID: blid, MapID: "m1", MapVersion: "v1", RegionID: "9", RegionType: "rid"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.assignRegion(blid, "m1", "9", "lounge"); err != nil {
		t.Fatal(err)
	}
	r, _ := h.svc.pick("")

	h.svc.creditMission(r, endDone([]string{"1", "2"}, 30, OutcomeDone)) // kitchen + one of two lounge areas
	if lastClean(t, h, "kitchen") == nil || lastClean(t, h, "lounge") != nil {
		t.Errorf("kitchen=%v lounge=%v: only complete rooms count", lastClean(t, h, "kitchen"), lastClean(t, h, "lounge"))
	}
	if m, _ := h.store.medianMinutes(blid, "kitchen"); m != 0 {
		t.Errorf("median = %d: a mission of two rooms has no per-room time", m)
	}

	h.svc.creditMission(r, endDone(nil, 55, OutcomeDone)) // whole home
	for _, id := range []string{"kitchen", "lounge", "bedroom"} {
		if lastClean(t, h, id) == nil {
			t.Errorf("whole-home clean did not credit %s", id)
		}
	}
	if lastClean(t, h, "office") != nil {
		t.Error("office has no area and cannot have been cleaned")
	}
}

func TestAttemptNeverMovesLastClean(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("lounge", ""))
	at := agendaNow.Add(-72 * time.Hour)
	if err := h.svc.AgendaCleaned("", "lounge", at, 0); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.AgendaAttempted("", "lounge", agendaNow.Add(-time.Hour), "interrupted"); err != nil {
		t.Fatal(err)
	}
	res, _ := h.svc.AgendaGet("")
	l := res.Rooms[0]
	if l.LastCleanedAt == nil || !l.LastCleanedAt.Equal(at) {
		t.Errorf("last clean = %v, want %v", l.LastCleanedAt, at)
	}
	if l.LastAttemptOutcome != "interrupted" || l.LastAttemptAt == nil {
		t.Errorf("attempt not recorded: %+v", l)
	}
	// An older success never moves the last clean back.
	if err := h.svc.AgendaCleaned("", "lounge", at.Add(-time.Hour), 0); err != nil {
		t.Fatal(err)
	}
	if got := lastClean(t, h, "lounge"); !got.Equal(at) {
		t.Errorf("last clean moved back to %v", got)
	}
}

func TestMedianMinutes(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("lounge", ""))
	for i, m := range []int{10, 30, 20, 0} { // 0: untimed, ignored
		if err := h.svc.AgendaCleaned("", "lounge", agendaNow.Add(time.Duration(i-10)*time.Hour), m); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := h.store.medianMinutes(blid, "lounge"); got != 20 {
		t.Errorf("median = %d, want 20", got)
	}
}

func TestStaleAreaRoomIsSkipped(t *testing.T) {
	h := agendaHarness(t)
	setAgenda(t, h, spec("kitchen", "daily"), spec("lounge", ""))
	if _, err := h.store.db.Exec(`UPDATE vacuum_regions SET source='cloud', removed=1 WHERE region_id='2'`); err != nil {
		t.Fatal(err)
	}
	res, _ := h.svc.AgendaGet("")
	if l := res.Rooms[1]; l.RoomID != "lounge" || l.Skip != myhome.VacuumSkipStaleArea || l.InSession {
		t.Errorf("lounge = %+v", l)
	}
}

// The agenda survives a restart: the database file is closed and reopened.
func TestAgendaPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "myhome.db")
	open := func() *Storage {
		db, err := sqlx.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		s, err := NewStorage(logr.Discard(), db)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := s.setAgenda(blid, []agendaRoomRecord{{RoomID: "kitchen", Cadence: "daily"}, {RoomID: "lounge", Cadence: "rotation"}}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.markCleaned(blid, "lounge", agendaNow, nil); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.setAgendaEnabled(blid, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.skipAgendaRoom(blid, "kitchen", agendaNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}

	s = open() // the second NewStorage must also leave the data alone
	rooms, err := s.agendaRooms(blid)
	if err != nil || len(rooms) != 2 {
		t.Fatalf("rooms = %+v, %v", rooms, err)
	}
	if rooms[0].RoomID != "kitchen" || rooms[0].Cadence != "daily" || !rooms[0].SkippedUntil.Valid {
		t.Errorf("kitchen = %+v", rooms[0])
	}
	if !rooms[1].LastCleanedAt.Valid || !rooms[1].LastCleanedAt.Time.Equal(agendaNow) {
		t.Errorf("lounge last clean = %+v, want %v", rooms[1].LastCleanedAt, agendaNow)
	}
	if on, _ := s.agendaEnabled(blid); !on {
		t.Error("enabled flag lost")
	}
}

// The verbs reach the service through the RPC registry.
func TestAgendaRPCHandlers(t *testing.T) {
	h := agendaHarness(t)
	verbs := []myhome.Verb{myhome.VacuumAgendaGet, myhome.VacuumAgendaSet, myhome.VacuumAgendaSkip, myhome.VacuumAgendaEnable}
	t.Cleanup(func() {
		for _, v := range verbs {
			myhome.UnregisterMethodHandler(v)
		}
	})
	h.svc.RegisterHandlers()
	call := func(v myhome.Verb, params any) *myhome.VacuumAgendaResult {
		t.Helper()
		m, err := myhome.Methods(v)
		if err != nil {
			t.Fatal(err)
		}
		out, err := m.ActionE(context.Background(), params)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		return out.(*myhome.VacuumAgendaResult)
	}
	call(myhome.VacuumAgendaSet, &myhome.VacuumAgendaSetParams{Rooms: []myhome.VacuumAgendaRoomSpec{spec("kitchen", "daily"), spec("lounge", "")}})
	call(myhome.VacuumAgendaEnable, &myhome.VacuumAgendaEnableParams{Enabled: true})
	call(myhome.VacuumAgendaSkip, &myhome.VacuumAgendaSkipParams{Room: "lounge"})
	res := call(myhome.VacuumAgendaGet, &myhome.VacuumParams{})
	if !res.Enabled || ids(res.Rooms) != "kitchen,lounge" || res.Rooms[1].Skip != myhome.VacuumSkipSkipped {
		t.Errorf("get = %+v", res)
	}
}

// ctl db export / import carries the whole agenda: configuration, flag, last
// clean, last attempt and run history (#918). The dump goes through JSON, as it
// does between the CLI and the daemon.
func TestAgendaExportImportRoundTrip(t *testing.T) {
	src := newDumpStorage(t)
	if err := src.setAgenda(blid, []agendaRoomRecord{
		{RoomID: "kitchen", Cadence: "daily"}, {RoomID: "lounge", Cadence: "rotation"}, {RoomID: "bedroom", Cadence: "rotation"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := src.setAgendaEnabled(blid, true); err != nil {
		t.Fatal(err)
	}
	if _, err := src.skipAgendaRoom(blid, "bedroom", agendaNow.Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	m := 25
	if _, err := src.markCleaned(blid, "lounge", agendaNow.Add(-72*time.Hour), &m); err != nil {
		t.Fatal(err)
	}
	if _, err := src.markAttempt(blid, "kitchen", agendaNow.Add(-time.Hour), "interrupted"); err != nil {
		t.Fatal(err)
	}

	dump, err := src.Export()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(dump)
	if err != nil {
		t.Fatal(err)
	}
	var wire myhome.VacuumDump
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}

	dst := newDumpStorage(t)
	res, err := dst.Import(&wire)
	if err != nil {
		t.Fatal(err)
	}
	if res.AgendaRooms != 3 || res.AgendaSettings != 1 || res.AgendaRuns != 1 {
		t.Errorf("import counts = %+v", res)
	}

	want, _ := src.agendaRooms(blid)
	got, err := dst.agendaRooms(blid)
	if err != nil || len(got) != 3 {
		t.Fatalf("imported rooms = %+v, %v", got, err)
	}
	for i := range want {
		w, g := want[i], got[i]
		if w.RoomID != g.RoomID || w.Position != g.Position || w.Cadence != g.Cadence || w.LastAttemptOutcome != g.LastAttemptOutcome ||
			w.SkippedUntil.Valid != g.SkippedUntil.Valid || !w.SkippedUntil.Time.Equal(g.SkippedUntil.Time) ||
			w.LastCleanedAt.Valid != g.LastCleanedAt.Valid || !w.LastCleanedAt.Time.Equal(g.LastCleanedAt.Time) ||
			w.LastAttemptAt.Valid != g.LastAttemptAt.Valid || !w.LastAttemptAt.Time.Equal(g.LastAttemptAt.Time) {
			t.Errorf("room %d: got %+v, want %+v", i, g, w)
		}
	}
	if on, _ := dst.agendaEnabled(blid); !on {
		t.Error("enabled flag lost")
	}
	if med, _ := dst.medianMinutes(blid, "lounge"); med != 25 {
		t.Errorf("median after import = %d, want 25", med)
	}
	// Importing twice replaces, never duplicates.
	if _, err := dst.Import(&wire); err != nil {
		t.Fatal(err)
	}
	if again, _ := dst.agendaRooms(blid); len(again) != 3 {
		t.Errorf("second import left %d rooms", len(again))
	}
	var runs int
	if err := dst.db.Get(&runs, `SELECT COUNT(*) FROM vacuum_agenda_runs`); err != nil || runs != 1 {
		t.Errorf("runs after two imports = %d, %v", runs, err)
	}
}
