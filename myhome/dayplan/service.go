package dayplan

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/ical"
	"github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/go-logr/logr"
	"github.com/jmoiron/sqlx"
)

// fetchDays is how far ahead calendars are read and cached. It is longer than
// PlanDays so that a cache kept through a long internet outage still covers
// the plan's window for a few weeks.
const fetchDays = 31

const awaySource = "away"

// Config is the day plan service configuration.
type Config struct {
	// AwayICalURL is the optional house away calendar. A secret: never logged.
	AwayICalURL string
	// Refresh is the period between two fetches and publications.
	Refresh time.Duration
	// FetchTimeout bounds each calendar fetch.
	FetchTimeout time.Duration
}

// FetchFunc reads a calendar and returns the dates it covers entirely in the
// fetchDays days from from (see ical.FetchCoveredDays).
type FetchFunc func(ctx context.Context, url string, from time.Time, n int) ([]string, error)

// Service fetches the calendars, keeps the last good dates of each, computes
// the plan, publishes it retained on myhome.DayPlanTopic and serves dayplan.get.
type Service struct {
	log     logr.Logger
	mc      mqtt.Client
	db      *sqlx.DB
	cfg     Config
	weekday func(time.Weekday) myhome.DayType
	rooms   func() (map[string]string, error) // room id -> booking calendar URL ("" for none)

	// Replaceable in tests.
	fetch FetchFunc
	now   func() time.Time

	mu        sync.Mutex
	sources   map[string]*sourceState
	lastRooms map[string]string
	plan      *myhome.DayPlan
}

type sourceState struct {
	urlHash     string
	days        map[string]bool
	lastSuccess time.Time
	ok          bool
	err         string
}

// New creates the service. weekday returns a weekday's default day type;
// rooms returns every room with its booking calendar URL.
func New(log logr.Logger, mc mqtt.Client, db *sqlx.DB, cfg Config, weekday func(time.Weekday) myhome.DayType, rooms func() (map[string]string, error)) (*Service, error) {
	if cfg.Refresh <= 0 {
		cfg.Refresh = time.Hour
	}
	if cfg.FetchTimeout <= 0 {
		cfg.FetchTimeout = 30 * time.Second
	}
	if weekday == nil {
		weekday = DefaultWeekday
	}
	client := &http.Client{Timeout: cfg.FetchTimeout}
	s := &Service{
		log:     log.WithName("dayplan.Service"),
		mc:      mc,
		db:      db,
		cfg:     cfg,
		weekday: weekday,
		rooms:   rooms,
		fetch: func(ctx context.Context, url string, from time.Time, n int) ([]string, error) {
			return ical.FetchCoveredDays(ctx, client, url, from, n)
		},
		now:     time.Now,
		sources: make(map[string]*sourceState),
	}
	if err := s.createTable(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) createTable() error {
	_, err := s.db.Exec(`
	CREATE TABLE IF NOT EXISTS dayplan_calendar_cache (
		source     TEXT    NOT NULL PRIMARY KEY,
		url_hash   TEXT    NOT NULL,
		days       TEXT    NOT NULL DEFAULT '[]',
		fetched_at INTEGER NOT NULL
	)`)
	return err
}

// RegisterHandlers registers the dayplan.get RPC verb.
func (s *Service) RegisterHandlers() {
	myhome.RegisterMethodHandler(myhome.DayPlanGet, func(ctx context.Context, _ any) (any, error) {
		p := s.Plan()
		if p == nil {
			return nil, fmt.Errorf("day plan not computed yet")
		}
		return p, nil
	})
}

// Plan returns the last computed plan, or nil before the first Refresh.
func (s *Service) Plan() *myhome.DayPlan {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plan
}

// Run refreshes the plan now, then every cfg.Refresh and just after each
// local midnight, until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	s.Refresh(ctx)
	ticker := time.NewTicker(s.cfg.Refresh)
	defer ticker.Stop()
	for {
		now := s.now()
		midnight := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 1, 0, now.Location())
		timer := time.NewTimer(midnight.Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-ticker.C:
		case <-timer.C:
		}
		timer.Stop()
		s.Refresh(ctx)
	}
}

// Refresh fetches every calendar, computes the plan and publishes it. A
// failed fetch keeps that calendar's last good dates (from memory, else from
// the database); a calendar never fetched contributes nothing, so its days
// fall back to the weekday defaults.
func (s *Service) Refresh(ctx context.Context) *myhome.DayPlan {
	now := s.now()

	rooms, err := s.rooms()
	s.mu.Lock()
	if err != nil {
		s.log.Error(err, "Failed to list rooms; keeping the previous list")
		rooms = s.lastRooms
	} else {
		s.lastRooms = rooms
	}
	s.mu.Unlock()

	want := make(map[string]string) // source -> URL
	if s.cfg.AwayICalURL != "" {
		want[awaySource] = s.cfg.AwayICalURL
	}
	roomIDs := make([]string, 0, len(rooms))
	for id, url := range rooms {
		roomIDs = append(roomIDs, id)
		if url != "" {
			want[roomSource(id)] = url
		}
	}
	sort.Strings(roomIDs)

	for source, url := range want {
		s.refreshSource(ctx, source, url, now)
	}

	s.mu.Lock()
	for source := range s.sources {
		if _, ok := want[source]; !ok {
			delete(s.sources, source)
		}
	}

	in := Inputs{Weekday: s.weekday, Rooms: roomIDs, Bookings: make(map[string]map[string]bool)}
	plan := &myhome.DayPlan{GeneratedAt: now}
	if st, ok := s.sources[awaySource]; ok {
		in.Away = st.days
		status := st.status()
		plan.AwayCalendar = &status
	}
	for _, id := range roomIDs {
		if st, ok := s.sources[roomSource(id)]; ok {
			in.Bookings[id] = st.days
			if plan.RoomCalendars == nil {
				plan.RoomCalendars = make(map[string]myhome.DayPlanCalendarStatus)
			}
			plan.RoomCalendars[id] = st.status()
		}
	}
	plan.Days = Compute(now, in)
	s.plan = plan
	s.mu.Unlock()

	if err := s.publish(ctx, plan); err != nil {
		s.log.Error(err, "Failed to publish the day plan")
	}
	return plan
}

func roomSource(roomID string) string { return "room:" + roomID }

func (st *sourceState) status() myhome.DayPlanCalendarStatus {
	return myhome.DayPlanCalendarStatus{OK: st.ok, LastSuccess: st.lastSuccess, Error: st.err}
}

func hashURL(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

func (s *Service) refreshSource(ctx context.Context, source, url string, now time.Time) {
	h := hashURL(url)
	dates, err := s.fetch(ctx, url, now, fetchDays)

	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.sources[source]
	if st != nil && st.urlHash != h {
		st = nil // the URL changed: the old dates belong to another calendar
	}
	if err == nil {
		days := make(map[string]bool, len(dates))
		for _, d := range dates {
			days[d] = true
		}
		s.sources[source] = &sourceState{urlHash: h, days: days, lastSuccess: now, ok: true}
		if perr := s.persist(source, h, dates, now); perr != nil {
			s.log.Error(perr, "Failed to cache calendar dates", "source", source)
		}
		s.log.Info("Calendar fetched", "source", source, "covered_days", len(dates))
		return
	}

	if st == nil {
		st = s.loadCached(source, h)
	}
	if st == nil {
		st = &sourceState{urlHash: h}
	}
	st.ok = false
	st.err = err.Error()
	s.sources[source] = st
	s.log.Error(err, "Calendar fetch failed; keeping the last good dates", "source", source, "cached_days", len(st.days), "last_success", st.lastSuccess)
}

func (s *Service) persist(source, urlHash string, dates []string, at time.Time) error {
	data, err := json.Marshal(dates)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
	INSERT INTO dayplan_calendar_cache (source, url_hash, days, fetched_at)
	VALUES (?, ?, ?, ?)
	ON CONFLICT(source) DO UPDATE SET
		url_hash   = excluded.url_hash,
		days       = excluded.days,
		fetched_at = excluded.fetched_at`,
		source, urlHash, string(data), at.Unix())
	return err
}

// loadCached returns the cached dates of source, or nil when there are none
// or they were fetched from another URL.
func (s *Service) loadCached(source, urlHash string) *sourceState {
	var row struct {
		URLHash   string `db:"url_hash"`
		Days      string `db:"days"`
		FetchedAt int64  `db:"fetched_at"`
	}
	err := s.db.Get(&row, `SELECT url_hash, days, fetched_at FROM dayplan_calendar_cache WHERE source = ?`, source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		s.log.Error(err, "Failed to read cached calendar dates", "source", source)
		return nil
	}
	if row.URLHash != urlHash {
		return nil
	}
	var dates []string
	if err := json.Unmarshal([]byte(row.Days), &dates); err != nil {
		s.log.Error(err, "Bad cached calendar dates", "source", source)
		return nil
	}
	days := make(map[string]bool, len(dates))
	for _, d := range dates {
		days[d] = true
	}
	return &sourceState{urlHash: urlHash, days: days, lastSuccess: time.Unix(row.FetchedAt, 0)}
}

func (s *Service) publish(ctx context.Context, plan *myhome.DayPlan) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return s.mc.Publish(ctx, myhome.DayPlanTopic, data, mqtt.AtLeastOnce, true, "dayplan")
}
