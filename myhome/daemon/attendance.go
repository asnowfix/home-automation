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
	sources, names := attendanceSources(log)
	if len(sources) == 0 {
		log.Info("Attendance Wi-Fi collector disabled: no usable access point (attendance.access_points, attendance.snmp_access_points)")
		return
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
	c.SetDisconnectAfter(options.Flags.AttendanceDisconnectAfter)
	go c.Run(ctx, options.Flags.AttendancePoll)
	log.Info("Attendance Wi-Fi collector started", "access_points", names, "poll", options.Flags.AttendancePoll)
}

// attendanceSources builds one station source per configured access point:
// ubus ones from attendance.access_points, SNMP ones from
// attendance.snmp_access_points. An SNMP access point with no client OID or no
// community is logged as an error and skipped, the others keep working. The
// community is never logged.
func attendanceSources(log logr.Logger) ([]attendance.StationSource, []string) {
	var sources []attendance.StationSource
	var names []string
	for _, ap := range options.Flags.AttendanceAccessPoints {
		sources = append(sources, attendance.NewUbusSource(ap, options.Flags.AttendanceAPUsername, options.Flags.AttendanceAPPassword))
		names = append(names, ap)
	}
	for _, ap := range options.Flags.AttendanceSNMPAccessPoints {
		switch {
		case options.Flags.AttendanceSNMPClientsOID == "":
			log.Error(nil, "SNMP access point skipped: no client OID configured (attendance.snmp_clients_oid)", "access_point", ap)
		case options.Flags.SNMPGetCommunity == "":
			log.Error(nil, "SNMP access point skipped: no community configured (snmp.get_community, MYHOME_SNMP_GET_COMMUNITY)", "access_point", ap)
		default:
			sources = append(sources, attendance.NewSNMPSource(ap, options.Flags.SNMPGetCommunity,
				options.Flags.AttendanceSNMPClientsOID, options.Flags.AttendanceSNMPCountOID))
			names = append(names, ap)
		}
	}
	return sources, names
}
