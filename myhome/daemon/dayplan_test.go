package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/spf13/viper"
)

func TestDayPlanConfigFromEnv(t *testing.T) {
	saved := options.DayPlanFlags
	t.Cleanup(func() { options.DayPlanFlags = saved })

	newViper := func() *viper.Viper {
		v := viper.New()
		v.SetEnvPrefix("MYHOME")
		v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
		v.AutomaticEnv()
		return v
	}

	// Defaults: no away calendar, 1h refresh, 30s fetch timeout.
	readDayPlanConfig(newViper())
	cfg := dayPlanConfig()
	if cfg.AwayICalURL != "" || cfg.Refresh != time.Hour || cfg.FetchTimeout != 30*time.Second {
		t.Errorf("defaults: away set=%v refresh=%v timeout=%v", cfg.AwayICalURL != "", cfg.Refresh, cfg.FetchTimeout)
	}

	t.Setenv("MYHOME_DAYPLAN_AWAY_ICAL_URL", "https://calendar.example.invalid/made-up/basic.ics")
	t.Setenv("MYHOME_DAYPLAN_REFRESH", "15m")
	t.Setenv("MYHOME_DAYPLAN_FETCH_TIMEOUT", "5s")
	readDayPlanConfig(newViper())
	cfg = dayPlanConfig()
	if cfg.AwayICalURL != "https://calendar.example.invalid/made-up/basic.ics" {
		t.Error("away calendar URL not read from MYHOME_DAYPLAN_AWAY_ICAL_URL")
	}
	if cfg.Refresh != 15*time.Minute || cfg.FetchTimeout != 5*time.Second {
		t.Errorf("env: refresh=%v timeout=%v", cfg.Refresh, cfg.FetchTimeout)
	}
}
