package vacuum

import (
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// Storage of the vacuum agenda (#918), in the same myhome.db as vacuum_regions.
// The agenda holds daemon room ids, never robot area ids: which areas make up a
// room is vacuum_regions.room_id (#751).

// agendaRoomRecord is one row of vacuum_agenda_rooms.
type agendaRoomRecord struct {
	BLID               string       `db:"blid"`
	RoomID             string       `db:"room_id"`
	Position           int          `db:"position"` // 1-based stored order
	Cadence            string       `db:"cadence"`
	SkippedUntil       sql.NullTime `db:"skipped_until"`
	LastCleanedAt      sql.NullTime `db:"last_cleaned_at"`
	LastAttemptAt      sql.NullTime `db:"last_attempt_at"`
	LastAttemptOutcome string       `db:"last_attempt_outcome"`
}

// medianWindow is how many of a room's most recent timed missions the median covers.
const medianWindow = 9

// agendaSchema creates the agenda tables. Existing columns are never altered:
// a later column is added with the COUNT(*) pragma_table_info check used for
// vacuum_regions (AGENTS.md "Database Patterns").
const agendaSchema = `
	CREATE TABLE IF NOT EXISTS vacuum_agenda_rooms (
		blid                 TEXT NOT NULL,
		room_id              TEXT NOT NULL,
		position             INTEGER NOT NULL,
		cadence              TEXT NOT NULL DEFAULT 'rotation',
		skipped_until        TIMESTAMP,
		last_cleaned_at      TIMESTAMP,
		last_attempt_at      TIMESTAMP,
		last_attempt_outcome TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (blid, room_id)
	);
	CREATE TABLE IF NOT EXISTS vacuum_agenda_settings (
		blid    TEXT PRIMARY KEY,
		enabled INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS vacuum_agenda_runs (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		blid            TEXT NOT NULL,
		room_id         TEXT NOT NULL,
		ended_at        TIMESTAMP NOT NULL,
		mission_minutes INTEGER
	);
	CREATE INDEX IF NOT EXISTS vacuum_agenda_runs_room ON vacuum_agenda_runs (blid, room_id, ended_at);
`

func (s *Storage) agendaRooms(blid string) ([]agendaRoomRecord, error) {
	var rs []agendaRoomRecord
	err := s.db.Select(&rs, `
		SELECT blid, room_id, position, cadence, skipped_until, last_cleaned_at, last_attempt_at, last_attempt_outcome
		FROM vacuum_agenda_rooms WHERE blid=? ORDER BY position`, blid)
	return rs, err
}

// setAgenda replaces the agenda in one transaction. A room that stays keeps its
// last clean and attempt; a room left out is deleted (its runs stay).
func (s *Storage) setAgenda(blid string, rooms []agendaRoomRecord) error {
	tx, err := s.db.Beginx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM vacuum_agenda_rooms WHERE blid=? AND room_id NOT IN (SELECT value FROM json_each(?))`,
		blid, jsonStrings(rooms)); err != nil {
		return err
	}
	for i, r := range rooms {
		if _, err := tx.Exec(`
			INSERT INTO vacuum_agenda_rooms (blid, room_id, position, cadence) VALUES (?, ?, ?, ?)
			ON CONFLICT(blid, room_id) DO UPDATE SET position=excluded.position, cadence=excluded.cadence`,
			blid, r.RoomID, i+1, r.Cadence); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// jsonStrings renders the room ids as a JSON array, for json_each.
func jsonStrings(rooms []agendaRoomRecord) string {
	b := []byte{'['}
	for i, r := range rooms {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, fmt.Sprintf("%q", r.RoomID)...)
	}
	return string(append(b, ']'))
}

// skipAgendaRoom sets (until non-zero) or clears (zero) the skip. It reports
// whether the room is in the agenda.
func (s *Storage) skipAgendaRoom(blid, roomID string, until time.Time) (bool, error) {
	var v any
	if !until.IsZero() {
		v = until.UTC()
	}
	res, err := s.db.Exec(`UPDATE vacuum_agenda_rooms SET skipped_until=? WHERE blid=? AND room_id=?`, v, blid, roomID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Storage) agendaEnabled(blid string) (bool, error) {
	var n int
	err := s.db.Get(&n, `SELECT COALESCE((SELECT enabled FROM vacuum_agenda_settings WHERE blid=?), 0)`, blid)
	return n != 0, err
}

func (s *Storage) setAgendaEnabled(blid string, enabled bool) error {
	_, err := s.db.Exec(`
		INSERT INTO vacuum_agenda_settings (blid, enabled) VALUES (?, ?)
		ON CONFLICT(blid) DO UPDATE SET enabled=excluded.enabled`, blid, enabled)
	return err
}

// markCleaned records a successful clean of an agenda room at the given time.
// minutes is the robot's cleaning time when the mission cleaned this room alone,
// nil otherwise. The last clean only moves forward. A room that is not in the
// agenda is ignored (false).
func (s *Storage) markCleaned(blid, roomID string, at time.Time, minutes *int) (bool, error) {
	tx, err := s.db.Beginx()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var in int
	if err := tx.Get(&in, `SELECT COUNT(*) FROM vacuum_agenda_rooms WHERE blid=? AND room_id=?`, blid, roomID); err != nil {
		return false, err
	}
	if in == 0 {
		return false, nil
	}
	if _, err := tx.Exec(`
		UPDATE vacuum_agenda_rooms SET last_cleaned_at=?
		WHERE blid=? AND room_id=? AND (last_cleaned_at IS NULL OR last_cleaned_at < ?)`,
		at.UTC(), blid, roomID, at.UTC()); err != nil {
		return false, err
	}
	var m any
	if minutes != nil {
		m = *minutes
	}
	if _, err := tx.Exec(`INSERT INTO vacuum_agenda_runs (blid, room_id, ended_at, mission_minutes) VALUES (?, ?, ?, ?)`,
		blid, roomID, at.UTC(), m); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// markAttempt records a mission that did not complete. It never touches the last clean.
func (s *Storage) markAttempt(blid, roomID string, at time.Time, outcome string) (bool, error) {
	res, err := s.db.Exec(`UPDATE vacuum_agenda_rooms SET last_attempt_at=?, last_attempt_outcome=? WHERE blid=? AND room_id=?`,
		at.UTC(), outcome, blid, roomID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// medianMinutes is the median of the room's last medianWindow timed missions, 0 if none.
func (s *Storage) medianMinutes(blid, roomID string) (int, error) {
	var ms []int
	if err := s.db.Select(&ms, `
		SELECT mission_minutes FROM vacuum_agenda_runs
		WHERE blid=? AND room_id=? AND mission_minutes IS NOT NULL AND mission_minutes > 0
		ORDER BY ended_at DESC, id DESC LIMIT ?`, blid, roomID, medianWindow); err != nil {
		return 0, err
	}
	if len(ms) == 0 {
		return 0, nil
	}
	sort.Ints(ms)
	if n := len(ms); n%2 == 0 {
		return (ms[n/2-1] + ms[n/2]) / 2, nil
	}
	return ms[len(ms)/2], nil
}
