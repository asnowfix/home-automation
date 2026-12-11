package daemon

import (
	"context"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/asnowfix/home-automation/myhome/dayplan"
	"github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/asnowfix/home-automation/myhome/rooms"
	"github.com/go-logr/logr"
	"github.com/jmoiron/sqlx"
	"github.com/spf13/viper"
)

// readDayPlanConfig loads the day plan settings (#946). Viper reads
// MYHOME_DAYPLAN_AWAY_ICAL_URL, MYHOME_DAYPLAN_REFRESH and
// MYHOME_DAYPLAN_FETCH_TIMEOUT from the environment (the packaged daemon's
// .env) or the config file. None is a CLI flag; the away calendar URL is a
// secret and belongs in .env only.
func readDayPlanConfig(v *viper.Viper) {
	v.SetDefault("dayplan.refresh", "1h")
	v.SetDefault("dayplan.fetch_timeout", "30s")
	options.DayPlanFlags.AwayICalURL = v.GetString("dayplan.away_ical_url")
	options.DayPlanFlags.Refresh = v.GetDuration("dayplan.refresh")
	options.DayPlanFlags.FetchTimeout = v.GetDuration("dayplan.fetch_timeout")
}

// dayPlanConfig is the day plan service configuration read by readDayPlanConfig.
func dayPlanConfig() dayplan.Config {
	return dayplan.Config{
		AwayICalURL:  options.DayPlanFlags.AwayICalURL,
		Refresh:      options.DayPlanFlags.Refresh,
		FetchTimeout: options.DayPlanFlags.FetchTimeout,
	}
}

// startDayPlan starts the day plan service (#946) next to the rooms service:
// the rooms' iCal URLs are the booking calendars, and the stored weekday
// defaults the fallback. It registers dayplan.get and publishes the plan on
// myhome/dayplan. A failure here leaves the rest of the daemon running.
func startDayPlan(ctx context.Context, log logr.Logger, mc mqtt.Client, db *sqlx.DB, rs *rooms.Storage) {
	cfg := dayPlanConfig()
	weekday := func(wd time.Weekday) myhome.DayType {
		if dt, err := rs.GetWeekdayDefault(int(wd)); err == nil && dt != "" {
			return dt
		}
		return dayplan.DefaultWeekday(wd)
	}
	roomCalendars := func() (map[string]string, error) {
		roomMap, err := rs.ListRooms()
		if err != nil {
			return nil, err
		}
		urls := make(map[string]string, len(roomMap))
		for id, r := range roomMap {
			urls[id] = r.ICalURL
		}
		return urls, nil
	}

	svc, err := dayplan.New(log, mc, db, cfg, weekday, roomCalendars)
	if err != nil {
		log.Error(err, "Failed to create the day plan service")
		return
	}
	svc.RegisterHandlers()
	go svc.Run(ctx)
	log.Info("Day plan service started", "away_calendar", cfg.AwayICalURL != "", "refresh", cfg.Refresh, "fetch_timeout", cfg.FetchTimeout)
}
