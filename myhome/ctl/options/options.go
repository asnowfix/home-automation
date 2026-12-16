package options

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/asnowfix/home-automation/internal/global"
	"github.com/asnowfix/home-automation/pkg/shelly/types"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/asnowfix/home-automation/pkg/version"

	"github.com/go-logr/logr"
	"github.com/spf13/viper"
	"sigs.k8s.io/yaml"
)

const HTTP_DEFAULT_PORT int = 6080

const PROMETHEUS_DEFAULT_PORT int = 9100

const MDNS_LOOKUP_DEFAULT_TIMEOUT time.Duration = 7 * time.Second

const MQTT_DEFAULT_TIMEOUT time.Duration = 14 * time.Second

const MQTT_DEFAULT_GRACE time.Duration = 2 * time.Second

const COMMAND_DEFAULT_TIMEOUT time.Duration = 0 // No timeout by default (wait indefinitely)

const DEVICE_REFRESH_INTERVAL time.Duration = 1 * time.Minute

const RECONCILE_DEFAULT_INTERVAL time.Duration = 1 * time.Hour

const MQTT_WATCHDOG_CHECK_INTERVAL time.Duration = 30 * time.Second

const MQTT_WATCHDOG_MAX_FAILURES int = 3

const MQTT_BROKER_CLIENT_LOG_INTERVAL time.Duration = 2 * time.Minute

// MQTT_BROKER_CLIENT_WRITES_PENDING: 0 means Mochi's own default (8192), not a literal cap.
const MQTT_BROKER_CLIENT_WRITES_PENDING int = 0

const MQTT_RECONNECT_INTERVAL time.Duration = 2 * time.Hour

const SHELLY_DEFAULT_RATE_LIMIT time.Duration = 200 * time.Millisecond

// SOLAR_STALE_AFTER is the default for --solar-stale-after: roughly 5x
// Beem's default 60s poll interval, so one or two missed polls don't
// immediately drop the source out of the aggregate sum.
const SOLAR_STALE_AFTER time.Duration = 5 * time.Minute

// ViperConfig holds the Viper configuration instance
var ViperConfig *viper.Viper

var Flags struct {
	CpuProfile                  string
	Verbose                     bool
	Debug                       bool
	Quiet                       bool
	Json                        bool
	MqttBroker                  string
	MqttTimeout                 time.Duration // the value taken by --mqtt-timeout / -T
	MqttGrace                   time.Duration // the value taken by --mqtt-grace / -G
	MdnsTimeout                 time.Duration // the value taken by --mdns-timeout / -M
	Wait                        time.Duration // the value taken by --command-timeout / -C
	RefreshInterval             time.Duration // the value taken by --refresh-interval / -R
	MqttWatchdogInterval        time.Duration // the value taken by --mqtt-watchdog-interval
	MqttWatchdogMaxFailures     int           // the value taken by --mqtt-watchdog-max-failures
	MqttReconnectInterval       time.Duration // the value taken by --mqtt-reconnect-interval
	MqttBrokerClientLogInterval time.Duration // the value taken by --mqtt-broker-client-log-interval
	MqttBrokerClientWritesPending int // the value taken by --mqtt-broker-client-writes-pending (0 = Mochi default)
	Via                         string
	SwitchId                    uint32
	EventsDir                   string
	UiPort                      int
	EnableGen1Proxy             bool
	EnableOccupancyService      bool
	OccupancyAwayAfter          time.Duration // --occupancy-away-after: quiet time before the house is "away" (#917); 0 disables
	EnableTemperatureService    bool
	EnableElectricityService    bool
	ElectricityCheapIntervals   string  // "HH:MM-HH:MM[,HH:MM-HH:MM]", e.g. "23:15-07:15"
	WeatherLatitude             float64 // decimal degrees
	WeatherLongitude            float64 // decimal degrees
	DisableWeatherPublisher     bool    // the value taken by --disable-weather-publisher (#700)
	EnableMetricsExporter       bool
	MetricsExporterPort         int
	MetricsExporterTopic        string
	ShellyRateLimit             time.Duration // the value taken by --shelly-rate-limit
	AutoSetup                   bool          // the value taken by --auto-setup / -A
	ReconcileInterval           time.Duration // the value taken by --reconcile-interval (0 disables)
	NoMdnsPublish               bool          // the value taken by --no-mdns-publish
	InstanceName                string        // the value taken by --instance / -I
	EventsDBPath                string        // path to events SQLite database
	EventsRetention             time.Duration // retention period for event records
	MetricsDBPath               string        // path to metrics (device-health time series) SQLite database
	MetricsRetention            time.Duration // retention period for metric samples
	EnableEventsService         bool          // whether to enable the event recording service
	RemoteProxy                 string        // the value taken by --remote-proxy; delegates /devices/... to a remote myhome daemon
	PoolDeviceID                string        // Shelly device ID for the pool pump
	PoolEnabled                 bool          // whether to enable pool runtime tracking
	BeemEmail                   string        // Beem Energy account email
	BeemPassword                string        // Beem Energy account password
	BeemPollInterval            time.Duration // Beem Energy poll interval
	SolarStaleAfter             time.Duration // solar aggregator: a source's last reading older than this is excluded from the sum
	SFRUsername                 string        // SFR box account username; from .env, never a flag
	SFRPassword                 string        // SFR box account password; from .env, never a flag
	AttendanceAccessPoints      []string      // attendance.access_points: ubus access points whose stations are recorded (#916); never a flag
	AttendancePoll              time.Duration // attendance.poll: station-list poll period
	AttendanceAPUsername        string        // attendance.ap_username: ubus login of the access points; from .env, never a flag
	AttendanceAPPassword        string        // attendance.ap_password: ubus password of the access points (may be empty); from .env, never a flag
	AttendanceSNMPAccessPoints  []string      // attendance.snmp_access_points: SNMP access points whose stations are recorded (#943); never a flag
	AttendanceSNMPClientsOID    string        // attendance.snmp_clients_oid: client-MAC column walked on the SNMP access points (vendor OID, configuration only)
	AttendanceSNMPCountOID      string        // attendance.snmp_count_oid: optional client-count scalar used as a cross-check
	AttendanceDisconnectAfter   time.Duration // attendance.disconnect_after: how long a known device must be missing before wifi.disconnected (#958)
	SNMPGetCommunity            string        // snmp.get_community: read-only SNMP v2c community; secret, from .env, never a flag
	VacuumBLID                  string        // robot vacuum id (BLID); from .env, never a flag
	VacuumPassword              string        // robot vacuum local password; from .env, never a flag
	VacuumHost                  string        // robot vacuum fixed address; empty = discovery by BLID; never a flag
	VacuumWake                  bool          // ICMP wake probe after a failed robot connect attempt (#630); default off
	VacuumBridge                bool          // publish robot state to MQTT and serve commands from it (#782); default off
	IRobotEmail                 string        // iRobot cloud account email, for room sync (#628); from .env, never a flag
	IRobotPassword              string        // iRobot cloud account password (#628); from .env, never a flag
	EnableNoticeService         bool          // whether to enable the notice service (motion rule + daily email digest)
	NoticeNightStart            string        // "HH:MM" start of the night window used by the motion rule
	NoticeNightEnd              string        // "HH:MM" end of the night window used by the motion rule
	NoticeDigestHour            int           // local hour (0-23) at which the daily notice digest email is sent
	SMTPHost                    string        // SMTP host, e.g. smtp.gmail.com
	SMTPPort                    int           // SMTP port, e.g. 587 (STARTTLS submission)
	SMTPUsername                string        // SMTP auth username
	SMTPPassword                string        // SMTP auth password (e.g. a Gmail App Password); from .env, never a flag
	SMTPFrom                    string        // envelope/header From address; empty disables email entirely
	SMTPTo                      string        // recipient address, or comma-separated list of addresses
}

// DayPlanFlags holds the day plan settings (#946), read by the daemon's
// readDayPlanConfig. Kept out of Flags so concurrent option additions rebase
// cleanly. None of them is a CLI flag.
var DayPlanFlags struct {
	AwayICalURL  string        // dayplan.away_ical_url: optional house away calendar; a secret, from .env only
	Refresh      time.Duration // dayplan.refresh: period between calendar fetches and plan publications
	FetchTimeout time.Duration // dayplan.fetch_timeout: timeout of one calendar fetch
}

var Via types.Channel

func CommandLineContext(ctx context.Context) context.Context {
	var cancel context.CancelFunc

	// Create the process-wide context that background services can use
	processCtx, processCancel := context.WithCancel(ctx)

	if Flags.Wait > 0 {
		ctx, cancel = context.WithTimeout(processCtx, Flags.Wait)
		ctx = context.WithValue(ctx, global.CancelKey, cancel)
	} else {
		ctx, cancel = context.WithCancel(processCtx)
		ctx = context.WithValue(ctx, global.CancelKey, cancel)
	}

	// Store the process-wide context so lazy-started services can access it
	ctx = context.WithValue(ctx, global.ProcessContextKey, processCtx)
	ctx = context.WithValue(ctx, global.VersionKey, version.GetVersion())

	go func() {
		log := logr.FromContextOrDiscard(ctx)
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt)
		signal.Notify(signals, syscall.SIGTERM)
		<-signals
		log.Info("Received signal")
		// Cancel both the operation context and the process context
		cancel()
		processCancel()
	}()
	return ctx
}

func Args(args []string) []string {
	if len(args) > 1 {
		return args[1:]
	}
	return make([]string, 0)
}

// PrintResult prints a result, optionally with a device name header.
// If deviceName is provided (non-empty), it prints a header before the result.
func PrintResult(out any, deviceName ...string) error {
	name := ""
	if len(deviceName) > 0 {
		name = deviceName[0]
	}

	if Flags.Json {
		var toMarshal any
		if name != "" {
			toMarshal = map[string]any{
				"device": name,
				"result": out,
			}
		} else {
			toMarshal = out
		}
		s, err := json.Marshal(toMarshal)
		if err != nil {
			return err
		}
		fmt.Println(string(s))
	} else {
		if name != "" {
			fmt.Printf("--- %s ---\n", name)
		}
		s, err := yaml.Marshal(out)
		if err != nil {
			return err
		}
		fmt.Print(string(s))
	}
	return nil
}
