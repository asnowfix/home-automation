package daemon

import (
	"context"
	"strings"

	"github.com/asnowfix/home-automation/myhome/attendance"
	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/asnowfix/home-automation/myhome/devices/impl"
	"github.com/asnowfix/home-automation/myhome/events"
	"github.com/go-logr/logr"
)

// startAttendance starts the Wi-Fi station collector (#916) when access
// points are configured. Degraded modes: an access point that does not answer
// is reported (wifi.ap_down) and the others keep being read; without the
// events service the collector runs but records nothing.
func startAttendance(ctx context.Context, log logr.Logger, dm *impl.DeviceManager, eventsSvc *events.Service) {
	aps := options.Flags.AttendanceAccessPoints
	if len(aps) == 0 {
		log.Info("Attendance Wi-Fi collector disabled: no access point configured (attendance.access_points)")
		return
	}
	sources := make([]attendance.StationSource, 0, len(aps))
	for _, ap := range aps {
		sources = append(sources, attendance.NewUbusSource(ap, options.Flags.AttendanceAPUsername, options.Flags.AttendanceAPPassword))
	}
	index := func(ctx context.Context) (map[string]string, error) {
		devs, err := dm.GetAllDevices(ctx)
		if err != nil {
			return nil, err
		}
		m := make(map[string]string, len(devs))
		for _, d := range devs {
			if d.MAC != "" {
				m[strings.ToLower(d.MAC)] = d.Id()
			}
		}
		return m, nil
	}
	var rec attendance.EventRecorder
	if eventsSvc != nil {
		rec = eventRecorder{events: eventsSvc}
	} else {
		log.Info("Events service disabled: Wi-Fi stations are read but not recorded")
	}
	c := attendance.NewWifiCollector(log, sources, index, rec)
	go c.Run(ctx, options.Flags.AttendancePoll)
	log.Info("Attendance Wi-Fi collector started", "access_points", aps, "poll", options.Flags.AttendancePoll)
}
