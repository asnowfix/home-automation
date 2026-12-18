package daemon

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/go-logr/logr/funcr"
	"github.com/spf13/viper"
)

// Documentation-range addresses and a made-up enterprise number: nothing here
// describes the real house.
const (
	testClientsOID = "1.3.6.1.4.1.99999.1.2"
	testCommunity  = "test-community-value"
)

func TestAttendanceSources(t *testing.T) {
	saved := options.Flags
	t.Cleanup(func() { options.Flags = saved })

	tests := []struct {
		name      string
		ubus      []string
		snmp      []string
		clients   string
		community string
		want      []string
		wantSkips int
	}{
		{"nothing configured", nil, nil, "", "", nil, 0},
		{"ubus only", []string{"192.0.2.1"}, nil, "", "", []string{"192.0.2.1"}, 0},
		{"snmp only starts the collector", nil, []string{"192.0.2.2"}, testClientsOID, testCommunity, []string{"192.0.2.2"}, 0},
		{"both share one collector", []string{"192.0.2.1"}, []string{"192.0.2.2"}, testClientsOID, testCommunity, []string{"192.0.2.1", "192.0.2.2"}, 0},
		{"no client OID skips snmp", []string{"192.0.2.1"}, []string{"192.0.2.2"}, "", testCommunity, []string{"192.0.2.1"}, 1},
		{"no community skips snmp", nil, []string{"192.0.2.2", "192.0.2.3"}, testClientsOID, "", nil, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options.Flags.AttendanceAccessPoints = tt.ubus
			options.Flags.AttendanceSNMPAccessPoints = tt.snmp
			options.Flags.AttendanceSNMPClientsOID = tt.clients
			options.Flags.SNMPGetCommunity = tt.community

			var mu sync.Mutex
			var buf strings.Builder
			log := funcr.New(func(prefix, args string) {
				mu.Lock()
				defer mu.Unlock()
				buf.WriteString(prefix + args + "\n")
			}, funcr.Options{})

			sources, names := attendanceSources(log)
			if len(sources) != len(tt.want) || len(names) != len(tt.want) {
				t.Fatalf("got %v, want %v", names, tt.want)
			}
			for i, n := range tt.want {
				if names[i] != n || sources[i].Name() != n {
					t.Errorf("source %d = %q/%q, want %q", i, names[i], sources[i].Name(), n)
				}
			}
			out := buf.String()
			if got := strings.Count(out, "skipped"); got != tt.wantSkips {
				t.Errorf("skip errors logged = %d, want %d (log: %s)", got, tt.wantSkips, out)
			}
			if strings.Contains(out, testCommunity) {
				t.Errorf("the community leaked into the log: %s", out)
			}
		})
	}
}

func TestAttendanceSNMPConfigFromEnv(t *testing.T) {
	saved := options.Flags
	t.Cleanup(func() { options.Flags = saved })

	t.Setenv("MYHOME_ATTENDANCE_SNMP_ACCESS_POINTS", "192.0.2.2 192.0.2.3")
	t.Setenv("MYHOME_ATTENDANCE_SNMP_CLIENTS_OID", testClientsOID)
	t.Setenv("MYHOME_ATTENDANCE_SNMP_COUNT_OID", "1.3.6.1.4.1.99999.1.1.0")
	t.Setenv("MYHOME_SNMP_GET_COMMUNITY", testCommunity)
	v := viper.New()
	v.SetEnvPrefix("MYHOME")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	readAttendanceConfig(v)

	f := options.Flags
	if len(f.AttendanceSNMPAccessPoints) != 2 || f.AttendanceSNMPAccessPoints[1] != "192.0.2.3" {
		t.Errorf("access points = %v", f.AttendanceSNMPAccessPoints)
	}
	if f.AttendanceSNMPClientsOID != testClientsOID || f.AttendanceSNMPCountOID != "1.3.6.1.4.1.99999.1.1.0" {
		t.Errorf("OIDs = %q, %q", f.AttendanceSNMPClientsOID, f.AttendanceSNMPCountOID)
	}
	if f.SNMPGetCommunity != testCommunity {
		t.Errorf("community not read from the environment")
	}
}

func TestAttendanceDisconnectAfterConfig(t *testing.T) {
	saved := options.Flags
	t.Cleanup(func() { options.Flags = saved })

	readAttendanceConfig(viper.New())
	if got := options.Flags.AttendanceDisconnectAfter; got != 15*time.Minute {
		t.Errorf("default = %v, want 15m", got)
	}

	t.Setenv("MYHOME_ATTENDANCE_DISCONNECT_AFTER", "7m")
	v := viper.New()
	v.SetEnvPrefix("MYHOME")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	readAttendanceConfig(v)
	if got := options.Flags.AttendanceDisconnectAfter; got != 7*time.Minute {
		t.Errorf("from env = %v, want 7m", got)
	}
}
