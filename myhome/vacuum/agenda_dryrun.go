package vacuum

import (
	"context"
	"encoding/json"

	"github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/asnowfix/home-automation/pkg/roomba"
)

// Dry run of the vacuum agenda trigger (#839, #917). The service listens to
// the occupancy service's retained away signal and records what the agenda
// would do: start a mission when the house becomes empty ("away"), and, when
// somebody comes back ("back", the away signal turning false), dock the robot
// only if the running mission was started by the agenda. A mission started by
// hand (web UI, CLI, app, button) is never interrupted. It never sends a
// command. The real scheduler, with room selection and the start delay, is
// #918/#919.
const (
	AgendaWouldStartEvent = "vacuum.agenda_would_start"
	AgendaBackEvent       = "vacuum.agenda_back"
)

// InitiatorAgenda is the initiator of a mission started by the agenda (#919).
const InitiatorAgenda = "agenda"

// awayMessage is the payload of the away topic (occupancy.AwayTopic).
type awayMessage struct {
	Away   bool   `json:"away"`
	Reason string `json:"reason"`
}

// WatchAway subscribes to the away topic and feeds Away until ctx ends. Only a
// daemon with a configured robot acts on it, so a follower records nothing.
func (s *Service) WatchAway(ctx context.Context, mc mqtt.Client, topic string) error {
	if !s.cfg.Enabled() {
		return nil
	}
	ch, err := mc.SubscribeWithTopic(ctx, topic, 8, "myhome/vacuum/agenda")
	if err != nil {
		return err
	}
	s.log.Info("Agenda dry run: watching the away signal", "topic", topic)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-ch:
				if !ok {
					return
				}
				var a awayMessage
				if err := json.Unmarshal(m.Payload(), &a); err != nil {
					s.log.Error(err, "Bad away message", "payload", string(m.Payload()))
					continue
				}
				s.Away(a.Away, a.Reason)
			}
		}
	}()
	return nil
}

// Away handles one away signal. Only edges count; the first message (often
// the retained one, at start) is an edge from unknown and is marked "first".
func (s *Service) Away(away bool, reason string) {
	r, err := s.pick("")
	if err != nil {
		return
	}
	s.mu.Lock()
	first := s.away == nil
	if !first && *s.away == away {
		s.mu.Unlock()
		return
	}
	s.away = &away
	inMission := r.missions.open != nil
	initiator := ""
	if inMission {
		initiator = r.missions.open.initiator
	}
	var st *roomba.Status
	if r.missions.prev != nil {
		c := *r.missions.prev
		st = &c
	}
	connected := r.connected
	s.mu.Unlock()

	data := map[string]any{"reason": reason}
	if first {
		data["first"] = true
	}
	if away {
		blocked := startBlockers(connected, inMission, st)
		data["ready"] = len(blocked) == 0
		if len(blocked) > 0 {
			data["blocked_by"] = blocked
		}
		s.recordTracked(r, []trackedEvent{{AgendaWouldStartEvent, "info", data}})
		return
	}
	// Back home: dock only the agenda's own mission.
	data["mission_running"] = inMission
	data["would_dock"] = inMission && initiator == InitiatorAgenda
	if inMission {
		data["initiator"] = initiator
	}
	s.recordTracked(r, []trackedEvent{{AgendaBackEvent, "info", data}})
}

// startBlockers lists why the agenda could not start a mission now (#839 §3).
func startBlockers(connected, inMission bool, st *roomba.Status) []string {
	var b []string
	if !connected {
		b = append(b, "not_connected")
	}
	if st == nil {
		return append(b, "no_state")
	}
	if inMission {
		b = append(b, "mission_running")
	}
	if st.BinFull {
		b = append(b, "bin_full")
	}
	if !st.BinPresent {
		b = append(b, "bin_missing")
	}
	if st.Phase != roomba.PhaseCharge {
		b = append(b, "not_docked")
	}
	return b
}
