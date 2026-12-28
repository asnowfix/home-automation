package daemon

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/attendance"
	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/asnowfix/home-automation/myhome/events/metricsdb"
	mqttclient "github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/asnowfix/home-automation/myhome/vacuum"
	"github.com/asnowfix/home-automation/pkg/sfr"
	"github.com/go-logr/logr"
	"github.com/kardianos/service"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func defaultMetricsDBPath() string {
	return "metrics.db"
}

func defaultEventsDBPath() string {
	return "events.db"
}

// loadConfigFile attempts to read myhome's YAML config into v (search paths
// and env binding must already be configured on v). A missing file is
// expected and benign — defaults/flags/env take over, matching the
// documented "config file is optional" behavior. A file that exists but
// fails to parse (e.g. a YAML syntax error) returns an error instead: a
// previous version silently fell back to defaults in that case, logging the
// same message as "no config file found" — which let a broken myhome.yaml
// run for weeks with every config key quietly ignored (see pool/solar
// options, which have no other way to be set short of CLI flags).
func loadConfigFile(v *viper.Viper, log logr.Logger) error {
	if err := v.ReadInConfig(); err == nil {
		log.Info("Loaded config from", "file", v.ConfigFileUsed())
		return nil
	} else if _, ok := err.(viper.ConfigFileNotFoundError); ok {
		log.Info("No config file found, using defaults and flags")
		return nil
	} else {
		return fmt.Errorf("config file %s exists but failed to parse: %w", v.ConfigFileUsed(), err)
	}
}

var disableGen1Proxy bool
var disableOccupancyService bool
var disableTemperatureService bool
var disableElectricityService bool
var disableAutoSetup bool
var disableEventsService bool

func init() {
	Cmd.AddCommand(runCmd)

	runCmd.Flags().BoolVarP(&disableDeviceManager, "disable-device-manager", "D", false, "Disable the device manager")
	runCmd.PersistentFlags().StringVarP(&options.Flags.MqttBroker, "mqtt-broker", "B", "", "Use given MQTT broker URL to communicate with Shelly devices (default is to discover it from the network)")
	runCmd.PersistentFlags().DurationVarP(&options.Flags.MdnsTimeout, "mdns-timeout", "M", options.MDNS_LOOKUP_DEFAULT_TIMEOUT, "Timeout for mDNS lookups")
	runCmd.PersistentFlags().DurationVarP(&options.Flags.MqttTimeout, "mqtt-timeout", "T", options.MQTT_DEFAULT_TIMEOUT, "Timeout for MQTT operations")
	runCmd.PersistentFlags().DurationVarP(&options.Flags.MqttGrace, "mqtt-grace", "G", options.MQTT_DEFAULT_GRACE, "MQTT disconnection grace period")
	runCmd.PersistentFlags().DurationVarP(&options.Flags.RefreshInterval, "refresh-interval", "R", options.DEVICE_REFRESH_INTERVAL, "Known devices refresh interval")
	runCmd.PersistentFlags().DurationVarP(&options.Flags.MqttWatchdogInterval, "mqtt-watchdog-interval", "W", options.MQTT_WATCHDOG_CHECK_INTERVAL, "MQTT watchdog check interval")
	runCmd.PersistentFlags().IntVarP(&options.Flags.MqttWatchdogMaxFailures, "mqtt-watchdog-max-failures", "F", options.MQTT_WATCHDOG_MAX_FAILURES, "MQTT watchdog max consecutive failures before restart")
	runCmd.PersistentFlags().DurationVar(&options.Flags.MqttReconnectInterval, "mqtt-reconnect-interval", options.MQTT_RECONNECT_INTERVAL, "Interval for periodic MQTT reconnection to refresh retained messages (0 to disable)")
	runCmd.PersistentFlags().DurationVar(&options.Flags.MqttBrokerClientLogInterval, "mqtt-broker-client-log-interval", options.MQTT_BROKER_CLIENT_LOG_INTERVAL, "Interval for logging MQTT broker connected clients (0 to disable)")
	runCmd.PersistentFlags().IntVar(&options.Flags.MqttBrokerClientWritesPending, "mqtt-broker-client-writes-pending", options.MQTT_BROKER_CLIENT_WRITES_PENDING, "Embedded MQTT broker: max pending outbound messages per client before drops (0 = Mochi default, 8192)")
	runCmd.PersistentFlags().StringVarP(&options.Flags.EventsDir, "events-dir", "E", "", "Directory to write received MQTT events as JSON files")
	runCmd.PersistentFlags().IntVarP(&options.Flags.UiPort, "ui-port", "p", options.HTTP_DEFAULT_PORT, "UI listen port (default "+strconv.Itoa(options.HTTP_DEFAULT_PORT)+")")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableGen1Proxy, "enable-gen1-proxy", false, "Enable the Gen1 HTTP->MQTT proxy (requires embedded broker)")
	runCmd.PersistentFlags().BoolVar(&disableGen1Proxy, "disable-gen1-proxy", false, "Disable the Gen1 HTTP->MQTT proxy (mutually exclusive with --enable-gen1-proxy)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableOccupancyService, "enable-occupancy-service", false, "Enable the occupancy service (auto-enabled with device manager)")
	runCmd.PersistentFlags().BoolVar(&disableOccupancyService, "disable-occupancy-service", false, "Disable the occupancy service (mutually exclusive with --enable-occupancy-service)")
	runCmd.PersistentFlags().DurationVar(&options.Flags.OccupancyAwayAfter, "occupancy-away-after", 15*time.Minute, "Time with no input change and no household phone seen before the house is considered away (0 disables the away signal)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableTemperatureService, "enable-temperature-service", false, "Enable the temperature service (auto-enabled with device manager)")
	runCmd.PersistentFlags().BoolVar(&disableTemperatureService, "disable-temperature-service", false, "Disable the temperature service (mutually exclusive with --enable-temperature-service)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableElectricityService, "enable-electricity-service", false, "Enable the electricity pricing publisher (auto-enabled with device manager)")
	runCmd.PersistentFlags().BoolVar(&disableElectricityService, "disable-electricity-service", false, "Disable the electricity pricing publisher (mutually exclusive with --enable-electricity-service)")
	runCmd.PersistentFlags().StringVar(&options.Flags.ElectricityCheapIntervals, "cheap-electricity", "23:15-07:15", "Cheap electricity window(s): HH:MM-HH:MM[,HH:MM-HH:MM]")
	runCmd.PersistentFlags().Float64Var(&options.Flags.WeatherLatitude, "weather-latitude", 0, "Location latitude for weather forecast (decimal degrees)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.DisableWeatherPublisher, "disable-weather-publisher", false, "Do not publish the retained weather forecast (myhome/weather/forecast)")
	runCmd.PersistentFlags().Float64Var(&options.Flags.WeatherLongitude, "weather-longitude", 0, "Location longitude for weather forecast (decimal degrees)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableMetricsExporter, "enable-metrics-exporter", false, "Enable the Prometheus metrics exporter (auto-enabled with device manager)")
	runCmd.PersistentFlags().IntVar(&options.Flags.MetricsExporterPort, "metrics-exporter-port", options.PROMETHEUS_DEFAULT_PORT, "Prometheus metrics exporter HTTP port")
	runCmd.PersistentFlags().StringVar(&options.Flags.MetricsExporterTopic, "metrics-exporter-topic", "shelly/metrics", "MQTT topic for Shelly device metrics")
	runCmd.PersistentFlags().BoolVar(&disableAutoSetup, "disable-auto-setup", false, "Disable automatic configuration of newly discovered unknown devices")
	runCmd.PersistentFlags().DurationVar(&options.Flags.ReconcileInterval, "reconcile-interval", options.RECONCILE_DEFAULT_INTERVAL, "Interval for re-applying canonical MQTT broker/NTP/Matter config to known devices over HTTP (0 to disable)")
	runCmd.PersistentFlags().BoolVar(&options.Flags.NoMdnsPublish, "no-mdns-publish", false, "Disable mDNS/Zeroconf publishing (useful for dev instances)")
	runCmd.PersistentFlags().StringVarP(&options.Flags.InstanceName, "instance", "I", "myhome", "Server instance name for RPC topics (default: myhome)")
	runCmd.PersistentFlags().StringVar(&options.Flags.EventsDBPath, "events-db", defaultEventsDBPath(), "Path to the events SQLite database")
	runCmd.PersistentFlags().DurationVar(&options.Flags.EventsRetention, "events-retention", 90*24*time.Hour, "Retention period for event records (default 90 days)")
	runCmd.PersistentFlags().StringVar(&options.Flags.MetricsDBPath, "metrics-db", defaultMetricsDBPath(), "Path to the device-health metrics SQLite database")
	runCmd.PersistentFlags().DurationVar(&options.Flags.MetricsRetention, "metrics-retention", metricsdb.DefaultRetention, "Retention period for metric samples (default 7 days)")
	runCmd.PersistentFlags().BoolVar(&disableEventsService, "disable-events-service", false, "Disable the event recording service")
	runCmd.PersistentFlags().StringVar(&options.Flags.RemoteProxy, "remote-proxy", "", "Forward /devices/... requests to a remote myhome daemon (e.g. http://home-pi:6080) instead of connecting directly")
	runCmd.PersistentFlags().DurationVar(&options.Flags.SolarStaleAfter, "solar-stale-after", options.SOLAR_STALE_AFTER, "Solar aggregator: exclude a source's reading from the total once it is older than this")
	runCmd.PersistentFlags().StringVar(&options.Flags.PoolDeviceID, "pool-device-id", "", "Pool Shelly device ID")
	runCmd.PersistentFlags().BoolVar(&options.Flags.PoolEnabled, "enable-pool", false, "Enable pool runtime tracking")
	runCmd.PersistentFlags().BoolVar(&options.Flags.EnableNoticeService, "enable-notice-service", false, "Enable the notice service (motion rule + daily email digest); requires the events and occupancy services")
	runCmd.PersistentFlags().StringVar(&options.Flags.NoticeNightStart, "notice-night-start", "22:00", "Night window start (HH:MM) used by the motion notice rule")
	runCmd.PersistentFlags().StringVar(&options.Flags.NoticeNightEnd, "notice-night-end", "06:00", "Night window end (HH:MM) used by the motion notice rule")
	runCmd.PersistentFlags().IntVar(&options.Flags.NoticeDigestHour, "notice-digest-hour", 8, "Local hour (0-23) at which the daily notice digest email is sent")
	runCmd.PersistentFlags().StringVar(&options.Flags.SMTPHost, "smtp-host", "smtp.gmail.com", "SMTP host for the notice digest email")
	runCmd.PersistentFlags().IntVar(&options.Flags.SMTPPort, "smtp-port", 587, "SMTP port for the notice digest email (STARTTLS submission)")
	runCmd.MarkFlagsMutuallyExclusive("enable-gen1-proxy", "disable-gen1-proxy")
	runCmd.MarkFlagsMutuallyExclusive("enable-occupancy-service", "disable-occupancy-service")
	runCmd.MarkFlagsMutuallyExclusive("enable-temperature-service", "disable-temperature-service")
	runCmd.MarkFlagsMutuallyExclusive("enable-electricity-service", "disable-electricity-service")
}

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Run MyHome in foreground",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		log, err := logr.FromContext(ctx)
		if err != nil {
			return err
		}

		// Initialize Viper and bind to flags
		v := viper.New()
		v.SetConfigName("myhome")
		v.SetConfigType("yaml")
		v.AddConfigPath(".")
		v.AddConfigPath("/etc/myhome/")
		v.AddConfigPath("$HOME/.myhome/")

		// Enable environment variable support
		v.SetEnvPrefix("MYHOME")
		v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
		v.AutomaticEnv()
		v.SetDefault("beem.poll_interval", "60s")

		if err := loadConfigFile(v, log); err != nil {
			return err
		}

		// Bind flags to viper (flags take precedence over config file)
		if err := v.BindPFlags(cmd.Flags()); err != nil {
			log.Error(err, "Failed to bind flags to viper")
		}
		if err := v.BindPFlags(cmd.PersistentFlags()); err != nil {
			log.Error(err, "Failed to bind persistent flags to viper")
		}

		// Read configuration values (prefer flags, then config file, then defaults)
		if v.IsSet("daemon.mqtt_broker") && !cmd.Flags().Changed("mqtt-broker") {
			options.Flags.MqttBroker = v.GetString("daemon.mqtt_broker")
		}
		if v.IsSet("daemon.mdns_timeout") && !cmd.Flags().Changed("mdns-timeout") {
			options.Flags.MdnsTimeout = v.GetDuration("daemon.mdns_timeout")
		}
		if v.IsSet("daemon.mqtt_timeout") && !cmd.Flags().Changed("mqtt-timeout") {
			options.Flags.MqttTimeout = v.GetDuration("daemon.mqtt_timeout")
		}
		if v.IsSet("daemon.mqtt_grace") && !cmd.Flags().Changed("mqtt-grace") {
			options.Flags.MqttGrace = v.GetDuration("daemon.mqtt_grace")
		}
		if v.IsSet("daemon.refresh_interval") && !cmd.Flags().Changed("refresh-interval") {
			options.Flags.RefreshInterval = v.GetDuration("daemon.refresh_interval")
		}
		if v.IsSet("daemon.mqtt_watchdog_interval") && !cmd.Flags().Changed("mqtt-watchdog-interval") {
			options.Flags.MqttWatchdogInterval = v.GetDuration("daemon.mqtt_watchdog_interval")
		}
		if v.IsSet("daemon.mqtt_watchdog_max_failures") && !cmd.Flags().Changed("mqtt-watchdog-max-failures") {
			options.Flags.MqttWatchdogMaxFailures = v.GetInt("daemon.mqtt_watchdog_max_failures")
		}
		if v.IsSet("daemon.mqtt_reconnect_interval") && !cmd.Flags().Changed("mqtt-reconnect-interval") {
			options.Flags.MqttReconnectInterval = v.GetDuration("daemon.mqtt_reconnect_interval")
		}
		if v.IsSet("daemon.mqtt_broker_client_log_interval") && !cmd.Flags().Changed("mqtt-broker-client-log-interval") {
			options.Flags.MqttBrokerClientLogInterval = v.GetDuration("daemon.mqtt_broker_client_log_interval")
		}
		if v.IsSet("daemon.mqtt_broker_client_writes_pending") && !cmd.Flags().Changed("mqtt-broker-client-writes-pending") {
			options.Flags.MqttBrokerClientWritesPending = v.GetInt("daemon.mqtt_broker_client_writes_pending")
		}
		if options.Flags.MqttBrokerClientWritesPending < 0 {
			return fmt.Errorf("invalid mqtt-broker-client-writes-pending %d: must be >= 0 (0 = Mochi default)", options.Flags.MqttBrokerClientWritesPending)
		}
		if v.IsSet("daemon.reconcile_interval") && !cmd.Flags().Changed("reconcile-interval") {
			options.Flags.ReconcileInterval = v.GetDuration("daemon.reconcile_interval")
		}
		if v.IsSet("daemon.events_dir") && !cmd.Flags().Changed("events-dir") {
			options.Flags.EventsDir = v.GetString("daemon.events_dir")
		}
		if v.IsSet("daemon.ui_port") && !cmd.Flags().Changed("ui-port") {
			options.Flags.UiPort = v.GetInt("daemon.ui_port")
		}
		if v.IsSet("daemon.enable_gen1_proxy") && !cmd.Flags().Changed("enable-gen1-proxy") {
			options.Flags.EnableGen1Proxy = v.GetBool("daemon.enable_gen1_proxy")
		}
		if v.IsSet("daemon.enable_occupancy_service") && !cmd.Flags().Changed("enable-occupancy-service") {
			options.Flags.EnableOccupancyService = v.GetBool("daemon.enable_occupancy_service")
		}
		if v.IsSet("daemon.occupancy_away_after") && !cmd.Flags().Changed("occupancy-away-after") {
			options.Flags.OccupancyAwayAfter = v.GetDuration("daemon.occupancy_away_after")
		}
		if v.IsSet("daemon.enable_temperature_service") && !cmd.Flags().Changed("enable-temperature-service") {
			options.Flags.EnableTemperatureService = v.GetBool("daemon.enable_temperature_service")
		}
		if v.IsSet("daemon.enable_electricity_service") && !cmd.Flags().Changed("enable-electricity-service") {
			options.Flags.EnableElectricityService = v.GetBool("daemon.enable_electricity_service")
		}
		if v.IsSet("electricity.cheap_intervals") && !cmd.Flags().Changed("cheap-electricity") {
			options.Flags.ElectricityCheapIntervals = v.GetString("electricity.cheap_intervals")
		}
		if v.IsSet("weather.latitude") && !cmd.Flags().Changed("weather-latitude") {
			options.Flags.WeatherLatitude = v.GetFloat64("weather.latitude")
		}
		if v.IsSet("weather.longitude") && !cmd.Flags().Changed("weather-longitude") {
			options.Flags.WeatherLongitude = v.GetFloat64("weather.longitude")
		}
		if v.IsSet("weather.disable_publisher") && !cmd.Flags().Changed("disable-weather-publisher") {
			options.Flags.DisableWeatherPublisher = v.GetBool("weather.disable_publisher")
		}
		if v.IsSet("daemon.disable_device_manager") && !cmd.Flags().Changed("disable-device-manager") {
			disableDeviceManager = v.GetBool("daemon.disable_device_manager")
		}
		if v.IsSet("daemon.remote_proxy") && !cmd.Flags().Changed("remote-proxy") {
			options.Flags.RemoteProxy = v.GetString("daemon.remote_proxy")
		}
		// Handle auto-setup flag (default is enabled, --disable-auto-setup disables it)
		// Config file can also disable it via daemon.disable_auto_setup: true
		if cmd.Flags().Changed("disable-auto-setup") && disableAutoSetup {
			options.Flags.AutoSetup = false
		} else if v.IsSet("daemon.disable_auto_setup") && v.GetBool("daemon.disable_auto_setup") {
			options.Flags.AutoSetup = false
		} else {
			// Default: auto-setup is enabled
			options.Flags.AutoSetup = true
		}

		// Handle Gen1 proxy flags with mutual exclusivity
		if cmd.Flags().Changed("disable-gen1-proxy") && disableGen1Proxy {
			options.Flags.EnableGen1Proxy = false
		} else if !cmd.Flags().Changed("enable-gen1-proxy") && !cmd.Flags().Changed("disable-gen1-proxy") {
			log.Info("Setting enable-gen1-proxy based on mqtt-broker flag")
			options.Flags.EnableGen1Proxy = options.Flags.MqttBroker == ""
		}

		// Handle occupancy service flags with mutual exclusivity
		// Auto-enable if device manager is enabled and not explicitly disabled
		if cmd.Flags().Changed("disable-occupancy-service") && disableOccupancyService {
			options.Flags.EnableOccupancyService = false
		} else if !cmd.Flags().Changed("enable-occupancy-service") && !cmd.Flags().Changed("disable-occupancy-service") {
			// Auto-enable with device manager
			options.Flags.EnableOccupancyService = !disableDeviceManager
			if options.Flags.EnableOccupancyService {
				log.Info("Auto-enabling occupancy service (device manager enabled)")
			}
		}

		// Handle temperature service flags with mutual exclusivity
		// Auto-enable if device manager is enabled and not explicitly disabled
		if cmd.Flags().Changed("disable-temperature-service") && disableTemperatureService {
			options.Flags.EnableTemperatureService = false
		} else if !cmd.Flags().Changed("enable-temperature-service") && !cmd.Flags().Changed("disable-temperature-service") {
			// Auto-enable with device manager
			options.Flags.EnableTemperatureService = !disableDeviceManager
			if options.Flags.EnableTemperatureService {
				log.Info("Auto-enabling temperature service (device manager enabled)")
			}
		}

		// Handle events service config from viper / flags
		if v.IsSet("events.db") && !cmd.Flags().Changed("events-db") {
			options.Flags.EventsDBPath = v.GetString("events.db")
		}
		if v.IsSet("events.retention") && !cmd.Flags().Changed("events-retention") {
			options.Flags.EventsRetention = v.GetDuration("events.retention")
		}
		// Metrics store config (metrics_store.* / MYHOME_METRICS_STORE_*)
		if v.IsSet("metrics_store.db") && !cmd.Flags().Changed("metrics-db") {
			options.Flags.MetricsDBPath = v.GetString("metrics_store.db")
		}
		if v.IsSet("metrics_store.retention") && !cmd.Flags().Changed("metrics-retention") {
			options.Flags.MetricsRetention = v.GetDuration("metrics_store.retention")
		}
		if cmd.Flags().Changed("disable-events-service") && disableEventsService {
			options.Flags.EnableEventsService = false
		} else if v.IsSet("events.enabled") && !v.GetBool("events.enabled") {
			options.Flags.EnableEventsService = false
		} else {
			options.Flags.EnableEventsService = !disableDeviceManager
			if options.Flags.EnableEventsService {
				log.Info("Auto-enabling events service (device manager enabled)")
			}
		}

		// Handle electricity service flags — auto-enable with device manager
		if cmd.Flags().Changed("disable-electricity-service") && disableElectricityService {
			options.Flags.EnableElectricityService = false
		} else if !cmd.Flags().Changed("enable-electricity-service") && !cmd.Flags().Changed("disable-electricity-service") {
			options.Flags.EnableElectricityService = !disableDeviceManager
			if options.Flags.EnableElectricityService {
				log.Info("Auto-enabling electricity service (device manager enabled)")
			}
		}

		// Handle notice service config from viper / flags. Unlike events/
		// occupancy/temperature, notice is not auto-enabled with the device
		// manager — it depends on both of those already being enabled and
		// on (optional) SMTP credentials, so an operator opts in explicitly.
		if v.IsSet("notice.enabled") && !cmd.Flags().Changed("enable-notice-service") {
			options.Flags.EnableNoticeService = v.GetBool("notice.enabled")
		}
		if v.IsSet("notice.night_start") && !cmd.Flags().Changed("notice-night-start") {
			options.Flags.NoticeNightStart = v.GetString("notice.night_start")
		}
		if v.IsSet("notice.night_end") && !cmd.Flags().Changed("notice-night-end") {
			options.Flags.NoticeNightEnd = v.GetString("notice.night_end")
		}
		if v.IsSet("notice.digest_hour") && !cmd.Flags().Changed("notice-digest-hour") {
			options.Flags.NoticeDigestHour = v.GetInt("notice.digest_hour")
		}
		if v.IsSet("smtp.host") && !cmd.Flags().Changed("smtp-host") {
			options.Flags.SMTPHost = v.GetString("smtp.host")
		}
		if v.IsSet("smtp.port") && !cmd.Flags().Changed("smtp-port") {
			options.Flags.SMTPPort = v.GetInt("smtp.port")
		}

		// SMTP credentials — Viper reads MYHOME_SMTP_USERNAME / MYHOME_SMTP_PASSWORD /
		// MYHOME_SMTP_FROM / MYHOME_SMTP_TO from the environment or config file.
		// Like Beem/SFR above, these are never CLI flags. Email sending is
		// skipped entirely (not an error) when smtp.from is empty — see
		// myhome/notify.New.
		options.Flags.SMTPUsername = v.GetString("smtp.username")
		options.Flags.SMTPPassword = v.GetString("smtp.password")
		options.Flags.SMTPFrom = v.GetString("smtp.from")
		options.Flags.SMTPTo = v.GetString("smtp.to")

		// Handle pool runtime tracker config from viper / flags
		if v.IsSet("pool.device_id") && !cmd.Flags().Changed("pool-device-id") {
			options.Flags.PoolDeviceID = v.GetString("pool.device_id")
		}
		if v.IsSet("pool.enabled") && !cmd.Flags().Changed("enable-pool") {
			options.Flags.PoolEnabled = v.GetBool("pool.enabled")
		}

		// Beem Energy: enabled automatically when both email and password are set
		options.Flags.BeemEmail = v.GetString("beem.email")
		options.Flags.BeemPassword = v.GetString("beem.password")
		options.Flags.BeemPollInterval = v.GetDuration("beem.poll_interval")

		// Solar aggregator: generic, not gated behind pool/Beem-specific flags.
		if v.IsSet("solar.stale_after") && !cmd.Flags().Changed("solar-stale-after") {
			options.Flags.SolarStaleAfter = v.GetDuration("solar.stale_after")
		}

		// SFR box credentials — Viper reads MYHOME_SFR_USERNAME / MYHOME_SFR_PASSWORD
		// from the environment or config file; auth is skipped if either is empty.
		options.Flags.SFRUsername = v.GetString("sfr.username")
		options.Flags.SFRPassword = v.GetString("sfr.password")
		sfr.Init(options.Flags.SFRUsername, options.Flags.SFRPassword)

		// Attendance (#916): access points whose Wi-Fi stations are recorded.
		// Like Beem/SFR, never CLI flags; the login belongs in .env.
		readAttendanceConfig(v)

		// Robot vacuum (#626): enabled automatically when both BLID and
		// password are set. See readVacuumConfig.
		readVacuumConfig(v)

		// Store Viper instance in global options for daemon to use
		options.ViperConfig = v

		// A Windows service must answer the Service Control Manager, else start
		// fails with error 1053. Everywhere else (foreground, systemd) run the
		// daemon directly so that a Run() error ends the process.
		asWindowsService := runtime.GOOS == "windows" && !service.Interactive()

		// Crash capture (#909): only the daemon installs it, never `ctl`.
		// The SCM starts services in System32, so anchor the directory.
		dir := crashDir
		if asWindowsService {
			dir = filepath.Join(serviceDataDir(), crashDir)
		}
		closeCrash, err := installCrashOutput(dir, time.Now())
		if err != nil {
			log.Error(err, "Crash output not installed, continuing without it")
		} else {
			defer closeCrash()
		}
		crashTestTrigger(log) // no-op unless built with -tags crashtest

		if asWindowsService {
			s, _, err := load(ctx, nil)
			if err != nil {
				return err
			}
			log.Info("Running as a Windows service")
			return s.Run()
		}

		daemon := NewDaemon(ctx)
		log.Info("Running in foreground")
		return daemon.Run()
	},
}

// readAttendanceConfig loads the attendance settings (#916). Viper reads
// MYHOME_ATTENDANCE_ACCESS_POINTS (space-separated), MYHOME_ATTENDANCE_POLL,
// MYHOME_ATTENDANCE_AP_USERNAME and MYHOME_ATTENDANCE_AP_PASSWORD from the
// environment (the packaged daemon's .env) or the config file. The access
// points' ubus login defaults to root with an empty password, which is what
// an OpenWrt-based access point with no device password accepts.
func readAttendanceConfig(v *viper.Viper) {
	v.SetDefault("attendance.poll", "60s")
	v.SetDefault("attendance.disconnect_after", attendance.DefaultDisconnectAfter.String())
	v.SetDefault("attendance.ap_username", "root")
	options.Flags.AttendanceAccessPoints = v.GetStringSlice("attendance.access_points")
	options.Flags.AttendancePoll = v.GetDuration("attendance.poll")
	options.Flags.AttendanceDisconnectAfter = v.GetDuration("attendance.disconnect_after")
	options.Flags.AttendanceAPUsername = v.GetString("attendance.ap_username")
	options.Flags.AttendanceAPPassword = v.GetString("attendance.ap_password")
	// SNMP access points (#943). The community is a secret: .env only.
	options.Flags.AttendanceSNMPAccessPoints = v.GetStringSlice("attendance.snmp_access_points")
	options.Flags.AttendanceSNMPClientsOID = v.GetString("attendance.snmp_clients_oid")
	options.Flags.AttendanceSNMPCountOID = v.GetString("attendance.snmp_count_oid")
	options.Flags.SNMPGetCommunity = v.GetString("snmp.get_community")
}

// readVacuumConfig loads the robot vacuum settings. Viper reads
// MYHOME_VACUUM_BLID / MYHOME_VACUUM_PASSWORD / MYHOME_VACUUM_HOST and the
// iRobot cloud account MYHOME_IROBOT_EMAIL / MYHOME_IROBOT_PASSWORD (#628) from
// the environment (the packaged daemon's .env) or the config file. Like
// Beem/SFR, these are never CLI flags, and the passwords belong in .env only.
func readVacuumConfig(v *viper.Viper) {
	options.Flags.VacuumBLID = v.GetString("vacuum.blid")
	options.Flags.VacuumPassword = v.GetString("vacuum.password")
	options.Flags.VacuumHost = v.GetString("vacuum.host")
	options.Flags.VacuumWake = v.GetBool("vacuum.wake")
	// The MQTT bridge (#782) is on by default since #917: it only acts when the
	// robot is configured, and it lets other daemons see the robot. Set
	// MYHOME_VACUUM_BRIDGE=false (or vacuum.bridge: false) to turn it off.
	v.SetDefault("vacuum.bridge", true)
	options.Flags.VacuumBridge = v.GetBool("vacuum.bridge")
	options.Flags.IRobotEmail = v.GetString("irobot.email")
	options.Flags.IRobotPassword = v.GetString("irobot.password")
}

// vacuumConfig is the vacuum service configuration read by readVacuumConfig.
func vacuumConfig() vacuum.Config {
	return vacuum.Config{
		BLID:     options.Flags.VacuumBLID,
		Password: options.Flags.VacuumPassword,
		Host:     options.Flags.VacuumHost,
		Wake:     options.Flags.VacuumWake,
		Bridge:   options.Flags.VacuumBridge,

		IRobotEmail:    options.Flags.IRobotEmail,
		IRobotPassword: options.Flags.IRobotPassword,
	}
}

// setVacuumWill registers the vacuum bridge's availability last-will through
// set (mqtt.SetWill in production) when the bridge is on and the robot is
// configured; otherwise it does nothing, so the MQTT client has no will.
func setVacuumWill(cfg vacuum.Config, set func(mqttclient.Will) error) error {
	if !cfg.Bridge || !cfg.Enabled() {
		return nil
	}
	return set(vacuum.AvailabilityWill(cfg.BLID, myhome.InstanceName))
}
