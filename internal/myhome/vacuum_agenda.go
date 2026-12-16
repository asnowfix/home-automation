package myhome

import "time"

// Vacuum agenda RPC types (#918, campaign #839). The agenda is an ordered list
// of daemon room ids; each room has a cadence and a persisted last successful
// clean time. A session is the daily rooms not cleaned today plus the next
// VacuumAgendaRotationRooms rotation rooms, the one cleaned longest ago first.

// Cadences of an agenda room.
const (
	VacuumCadenceDaily    = "daily"    // cleaned once a day (the kitchen)
	VacuumCadenceRotation = "rotation" // cleaned in turn, the room cleaned longest ago first
)

// VacuumAgendaRotationRooms is how many rotation rooms a session holds (owner, #839 Q1).
const VacuumAgendaRotationRooms = 2

// Why an agenda room cannot be cleaned now (VacuumAgendaRoom.Skip).
const (
	VacuumSkipNoArea    = "no_area"    // no robot area is assigned to the room (vacuum.roomassign)
	VacuumSkipStaleArea = "stale_area" // every area assigned to it is stale
	VacuumSkipSkipped   = "skipped"    // skipped by the owner until SkippedUntil
)

// VacuumAgendaRoomSpec is one room of vacuum.agenda.set, in the order wanted.
type VacuumAgendaRoomSpec struct {
	Room    string `json:"room"`    // daemon room id or name
	Cadence string `json:"cadence"` // VacuumCadenceDaily or VacuumCadenceRotation; empty means rotation
}

// VacuumAgendaSetParams replaces the agenda. Rooms that stay in the list keep
// their last clean time; rooms left out lose their place (their history stays).
type VacuumAgendaSetParams struct {
	Robot string                 `json:"robot,omitempty"`
	Rooms []VacuumAgendaRoomSpec `json:"rooms"`
}

// VacuumAgendaSkipParams skips a room until Until (zero: 24 hours from now),
// or lifts the skip with Clear.
type VacuumAgendaSkipParams struct {
	Robot string    `json:"robot,omitempty"`
	Room  string    `json:"room"`
	Until time.Time `json:"until,omitzero"`
	Clear bool      `json:"clear,omitempty"`
}

// VacuumAgendaEnableParams switches the automation on or off. It is off until
// enabled; the agenda can be edited and read either way.
type VacuumAgendaEnableParams struct {
	Robot   string `json:"robot,omitempty"`
	Enabled bool   `json:"enabled"`
}

// VacuumAgendaRoom is one agenda room as vacuum.agenda.get returns it, ready to render.
type VacuumAgendaRoom struct {
	RoomID  string `json:"room_id"`
	Cadence string `json:"cadence"`
	// Position is the stored order, 1-based.
	Position int `json:"position"`
	// InSession is true for the rooms of the next session; Order is their
	// 1-based rank in it (0 when not in the session).
	InSession bool `json:"in_session"`
	Order     int  `json:"order,omitempty"`
	// Skip is empty when the room can be cleaned, else one of the VacuumSkip* reasons.
	Skip         string     `json:"skip,omitempty"`
	SkippedUntil *time.Time `json:"skipped_until,omitempty"`
	Areas        int        `json:"areas"` // usable (not stale) areas assigned to the room
	// LastCleanedAt is the last successful clean (a mission that ended done);
	// nil if the room never was.
	LastCleanedAt *time.Time `json:"last_cleaned_at,omitempty"`
	// LastAttemptAt and LastAttemptOutcome describe the latest mission that did
	// not complete (interrupted, aborted, ...); they never move LastCleanedAt.
	LastAttemptAt      *time.Time `json:"last_attempt_at,omitempty"`
	LastAttemptOutcome string     `json:"last_attempt_outcome,omitempty"`
	// MedianMinutes is the median robot cleaning time of the room's recent
	// successful single-room missions; 0 when none was measured.
	MedianMinutes int `json:"median_minutes,omitempty"`
}

// VacuumAgendaResult is the result of every vacuum.agenda.* verb. Rooms holds
// the next session's rooms first (daily rooms due, then rotation rooms), then
// the remaining usable rotation rooms in order, the daily rooms already cleaned
// today, and last the rooms that cannot be cleaned, with the reason.
type VacuumAgendaResult struct {
	Enabled bool               `json:"enabled"`
	Rooms   []VacuumAgendaRoom `json:"rooms"`
}
