package occupancy

import (
	"context"
	"encoding/json"
	"time"

	"github.com/asnowfix/home-automation/myhome/mqtt"
)

// The "away" signal (#916, minimal form in #917): the house is considered
// empty once AwayAfter has passed with no input change and no household phone
// seen. It is separate from the occupancy window (12 h), which the notice
// service keeps using. Nothing acts on it yet: it is published and recorded so
// that its reliability can be measured before the vacuum agenda (#919) uses it.

// AwayTopic is the retained topic of the away signal: {"away":bool,"reason":"..."}.
const AwayTopic = "myhome/occupancy/away"

// AwayChangedEvent is recorded in events.db on every change of the away signal.
const AwayChangedEvent = "occupancy.away_changed"

// DefaultAwayAfter is the default delay before the house is considered away.
const DefaultAwayAfter = 15 * time.Minute

// SetAwayAfter sets the away delay; 0 disables the away signal. Call before Start.
func (s *Service) SetAwayAfter(d time.Duration) *Service {
	s.awayAfter = d
	return s
}

// awayEnabled reports whether the away signal runs. With no phone to look for,
// the house can never be assumed empty (owner rule, #916), so it does not.
func (s *Service) awayEnabled() bool { return s.awayAfter > 0 && len(s.mobileDevices) > 0 }

// startAway arms the away timer at start: with no activity at all during
// AwayAfter, the house is away.
func (s *Service) startAway() {
	if s.awayAfter <= 0 {
		s.log.Info("Away signal disabled (away_after is 0)")
		return
	}
	if len(s.mobileDevices) == 0 {
		s.log.Info("WARNING: no household phone configured: the away signal is never true")
		return
	}
	s.mu.Lock()
	s.armAwayLocked()
	s.mu.Unlock()
	s.log.Info("Away signal enabled", "away_after", s.awayAfter, "topic", AwayTopic)
}

// armAwayLocked (re)starts the away timer. A timer that fires after being
// superseded sees a newer generation and does nothing.
func (s *Service) armAwayLocked() {
	if s.awayTimer != nil {
		s.awayTimer.Stop()
	}
	s.awayGen++
	gen := s.awayGen
	s.awayTimer = time.AfterFunc(s.awayAfter, func() { s.awayExpired(gen) })
}

// activity is called on every input change or phone sighting.
func (s *Service) activity(cause string) {
	if !s.awayEnabled() {
		return
	}
	s.mu.Lock()
	s.armAwayLocked()
	changed := s.away == nil || *s.away
	first := s.away == nil
	f := false
	s.away = &f
	s.mu.Unlock()
	if changed {
		s.publishAway(false, cause, first)
	}
}

func (s *Service) awayExpired(gen uint64) {
	s.mu.Lock()
	if gen != s.awayGen || s.ctx.Err() != nil || s.away != nil && *s.away {
		s.mu.Unlock()
		return
	}
	first := s.away == nil
	t := true
	s.away = &t
	s.mu.Unlock()
	s.publishAway(true, CauseTimeout, first)
}

// IsAway reports the current away signal (false until it has been computed).
func (s *Service) IsAway() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.away != nil && *s.away
}

func (s *Service) publishAway(away bool, cause string, first bool) {
	b, err := json.Marshal(map[string]any{"away": away, "reason": cause})
	if err != nil {
		s.log.Error(err, "Failed to marshal away signal")
		return
	}
	s.mc.Publish(s.ctx, AwayTopic, b, mqtt.AtLeastOnce, true /*retain*/, "myhome/occupancy")
	s.log.Info("Away signal changed", "away", away, "cause", cause, "first", first)

	s.mu.Lock()
	rec := s.recorder
	s.mu.Unlock()
	if rec == nil {
		return
	}
	data := map[string]any{"away": away, "reason": cause, "after": s.awayAfter.String()}
	if first {
		data["first"] = true
	}
	db, err := json.Marshal(data)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := rec.RecordEvent(ctx, "house", "occupancy", AwayChangedEvent, "info", string(db)); err != nil {
		s.log.Error(err, "Failed to record away change")
	}
}
