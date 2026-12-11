package daemon

import (
	"context"
	"fmt"
	"net/http"
	_ "net/http/pprof"
	"time"

	"github.com/asnowfix/home-automation/internal/global"
	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/internal/myhome/accounts"
	"github.com/asnowfix/home-automation/internal/myhome/energy"
	mynet "github.com/asnowfix/home-automation/internal/myhome/net"
	myhomesfr "github.com/asnowfix/home-automation/internal/myhome/sfr"
	shellygen2l "github.com/asnowfix/home-automation/internal/myhome/shelly/gen2"
	"github.com/asnowfix/home-automation/internal/myhome/ui"
	"github.com/asnowfix/home-automation/myhome/alert"
	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/asnowfix/home-automation/myhome/devices/impl"
	"github.com/asnowfix/home-automation/myhome/electricity"
	"github.com/asnowfix/home-automation/myhome/events"
	"github.com/asnowfix/home-automation/myhome/events/metricsdb"
	"github.com/asnowfix/home-automation/myhome/fetchproxy"
	"github.com/asnowfix/home-automation/myhome/homedrive"
	"github.com/asnowfix/home-automation/myhome/ical"
	"github.com/asnowfix/home-automation/myhome/metrics"
	mqttclient "github.com/asnowfix/home-automation/myhome/mqtt"
	mqttserver "github.com/asnowfix/home-automation/myhome/mqtt"
	"github.com/asnowfix/home-automation/myhome/notice"
	"github.com/asnowfix/home-automation/myhome/notify"
	"github.com/asnowfix/home-automation/myhome/occupancy"
	"github.com/asnowfix/home-automation/myhome/rooms"
	"github.com/asnowfix/home-automation/myhome/storage"
	"github.com/asnowfix/home-automation/myhome/vacuum"
	"github.com/asnowfix/home-automation/myhome/weather"
	beem "github.com/asnowfix/home-automation/pkg/beem"
	"github.com/asnowfix/home-automation/pkg/shelly"
	shellycloud "github.com/asnowfix/home-automation/pkg/shelly/cloud"
	"github.com/asnowfix/home-automation/pkg/shelly/gen1"
	shellymqtt "github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/version"
	shellyshelly "github.com/asnowfix/home-automation/pkg/shelly/shelly"
	shellytypes "github.com/asnowfix/home-automation/pkg/shelly/types"
	"github.com/go-logr/logr"
	"github.com/kardianos/service"
)

type daemon struct {
	ctx              context.Context
	cancel           context.CancelFunc
	dm               *impl.DeviceManager
	rpc              myhome.Server
	occupancyService *occupancy.Service
}

type Config struct {
	RefreshInterval time.Duration `json:"refresh_interval"`
}

var DefaultConfig = Config{
	RefreshInterval: 3 * time.Minute,
}

// reportingMailer wraps a notify.Mailer to report each Send outcome into the
// accounts registry, without notify (a leaf, provider-agnostic package)
// needing to know about account-status tracking.
type reportingMailer struct {
	notify.Mailer
	registry *accounts.Registry
}

func (m *reportingMailer) Send(ctx context.Context, subject, body string) error {
	err := m.Mailer.Send(ctx, subject, body)
	m.registry.Report("smtp", err)
	return err
}

func NewDaemon(ctx context.Context) *daemon {
	return &daemon{
		ctx:    ctx,
		cancel: ctx.Value(global.CancelKey).(context.CancelFunc),
	}
}

// discoverLocation tries each source in priority order and returns the first that succeeds.
// Priority: Shelly cloud-connected device → IP geolocation.
// Returns zero lat/lon only if all sources fail (caller should skip the weather publisher).
func discoverLocation(ctx context.Context, log logr.Logger, dm *impl.DeviceManager) (lat, lon float64, source string) {
	log = log.WithName("location.discover")

	devices, err := dm.GetAllDevices(ctx)
	if err != nil {
		log.V(1).Info("Could not list devices for location discovery", "error", err)
	} else {
		for _, d := range devices {
			id := d.Id()
			if shelly.IsBluDevice(id) || shelly.IsGen1Device(id) {
				continue
			}
			sd, ok := d.Impl().(*shelly.Device)
			if !ok || sd == nil {
				continue
			}
			lat, lon, err = shellyLocation(ctx, sd)
			if err != nil {
				log.V(1).Info("Shelly location failed", "device", id, "error", err)
				continue
			}
			log.Info("Location discovered via Shelly", "device", id, "lat", lat, "lon", lon)
			return lat, lon, "shelly:" + id
		}
	}

	lat, lon, err = weather.IPGeoLocation(ctx)
	if err != nil {
		log.V(1).Info("IP geolocation failed", "error", err)
		return 0, 0, ""
	}
	log.Info("Location discovered via IP geolocation", "lat", lat, "lon", lon)
	return lat, lon, "ip-geolocation"
}

// shellyLocation calls Cloud.GetStatus and Shelly.DetectLocation on one device.
func shellyLocation(ctx context.Context, sd *shelly.Device) (float64, float64, error) {
	raw, err := sd.CallE(ctx, shellytypes.ChannelHttp, shellycloud.GetStatus.String(), nil)
	if err != nil {
		return 0, 0, fmt.Errorf("Cloud.GetStatus: %w", err)
	}
	status, ok := raw.(*shellycloud.Status)
	if !ok || !status.Connected {
		return 0, 0, fmt.Errorf("not cloud-connected")
	}

	raw, err = sd.CallE(ctx, shellytypes.ChannelHttp, shellyshelly.DetectLocation.String(), nil)
	if err != nil {
		return 0, 0, fmt.Errorf("Shelly.DetectLocation: %w", err)
	}
	loc, ok := raw.(*shellyshelly.DetectLocationResponse)
	if !ok || (loc.Lat == 0 && loc.Lon == 0) {
		return 0, 0, fmt.Errorf("empty location response")
	}
	return loc.Lat, loc.Lon, nil
}

func (d *daemon) Start(s service.Service) error {
	// Start should not block. Do the actual work async.
	go d.Run()
	return nil
}

func (d *daemon) Stop(s service.Service) error {
	d.cancel()
	return nil
}

func (d *daemon) Run() error {
	log, err := logr.FromContext(d.ctx)
	if err != nil {
		return err
	}

	// Set the instance name for RPC topics
	if options.Flags.InstanceName != "" {
		myhome.InstanceName = options.Flags.InstanceName
	}
	log.Info("Starting MyHome daemon", "instance", myhome.InstanceName)

	// Start pprof HTTP server for profiling
	go func() {
		log.Info("Starting pprof server on :6060")
		if err := http.ListenAndServe(":6060", nil); err != nil {
			log.Error(err, "pprof server failed")
		}
	}()

	var disableEmbeddedMqttBroker bool = len(options.Flags.MqttBroker) != 0

	resolver := mynet.MyResolver(log.WithName("mynet.Resolver"))

	// Conditionally start the embedded MQTT broker
	var mqttBrokerAddr string
	if !disableEmbeddedMqttBroker {
		log.Info("Starting embedded MQTT broker")

		err := mqttserver.Broker(d.ctx, log, resolver, "myhome", nil, options.Flags.MqttBrokerClientLogInterval, options.Flags.NoMdnsPublish, options.ViperConfig, options.Flags.MqttBrokerClientWritesPending)
		if err != nil {
			log.Error(err, "Failed to initialize MyHome")
			return err
		}
		// Connect to localhost when using embedded broker
		// Include port so GetServer() returns host:port correctly
		mqttBrokerAddr = fmt.Sprintf("localhost:%d", mqttclient.PRIVATE_PORT)

		// Get broker readiness initial delay from config
		readinessInitialDelay := 500 * time.Millisecond // default 500ms

		if options.ViperConfig != nil {
			if options.ViperConfig.IsSet("daemon.broker_readiness_initial_delay") {
				readinessInitialDelay = options.ViperConfig.GetDuration("daemon.broker_readiness_initial_delay")
			}
		}

		// Give embedded broker time to complete async initialization
		// Mochi MQTT's Serve() is non-blocking and listeners start asynchronously
		if readinessInitialDelay > 0 {
			log.Info("Waiting for embedded broker async initialization", "delay", readinessInitialDelay)
			time.Sleep(readinessInitialDelay)
		}
	} else {
		log.Info("Embedded MQTT broker disabled")
		mqttBrokerAddr = options.Flags.MqttBroker
	}

	// The vacuum bridge's last-will must be set before the client is created.
	if err := setVacuumWill(vacuumConfig(), mqttclient.SetWill); err != nil {
		log.Error(err, "Failed to set the vacuum bridge's MQTT last-will; followers rely on its heartbeat")
	}

	// Connect to the network's MQTT broker or use the embedded broker
	err = mqttclient.NewClientE(d.ctx, mqttBrokerAddr, myhome.InstanceName, options.Flags.MdnsTimeout, options.Flags.MqttTimeout, options.Flags.MqttGrace, options.Flags.MqttReconnectInterval, false)
	if err != nil {
		log.Error(err, "Failed to initialize MQTT client")
		return err
	}

	// Start the MQTT client and get the client instance
	mc, err := mqttclient.GetClientE(d.ctx)
	if err != nil {
		log.Error(err, "Failed to start MQTT client")
		return err
	}
	defer mc.Close()

	// Composition root: wrap d.ctx with the MQTT client exactly once, so
	// everything downstream (pkg/shelly/mqtt.GetClient) can retrieve it from
	// ctx instead of a process-global. See pkg/shelly/mqtt/client.go.
	d.ctx = shellymqtt.NewContextWithClient(d.ctx, mc)

	shelly.Init(log, mc, options.Flags.MqttTimeout, options.Flags.ShellyRateLimit)

	// Start the main HTTP server (as a Mux), given to every other servers started below
	// mux := http.NewServeMux()

	// Start Gen1 (HTTP->MQTT) proxy (auto-enabled with embedded MQTT broker)
	if options.Flags.EnableGen1Proxy {
		log.Info("Starting Gen1 (HTTP->MQTT) proxy")
		gen1.StartHttp2MqttProxy(logr.NewContext(d.ctx, log.WithName("gen1")), 8888, mc)
	} else {
		log.Info("Gen1 (HTTP->MQTT) proxy disabled")
	}

	// Start Occupancy service (MQTT only)
	if options.Flags.EnableOccupancyService {
		log.Info("Starting occupancy service")

		// Create occupancy service
		d.occupancyService = occupancy.NewService(
			d.ctx,
			log.WithName("occupancy"),
			mc,
			12*time.Hour,
			5*time.Minute,
			[]string{"iPhone"},
		).SetAwayAfter(options.Flags.OccupancyAwayAfter)

		// Start Occupancy service
		if err := d.occupancyService.Start(); err != nil {
			log.Error(err, "Failed to start occupancy HTTP service")
			return err
		}

		log.Info("Occupancy service started (HTTP on :8889, RPC will be registered with device manager)")
	} else {
		log.Info("Occupancy service disabled")
	}

	// Start Prometheus Metrics Exporter (auto-enabled with device manager)
	if options.Flags.EnableMetricsExporter {
		log.Info("Starting Prometheus metrics exporter")

		httpAddr := fmt.Sprintf(":%d", options.Flags.MetricsExporterPort)
		exporter := metrics.NewExporter(
			d.ctx,
			log.WithName("metrics"),
			mc,
			options.Flags.MetricsExporterTopic,
			httpAddr,
		)

		if err := exporter.Start(); err != nil {
			log.Error(err, "Failed to start metrics exporter")
			return err
		}

		log.Info("Prometheus metrics exporter started",
			"http_addr", httpAddr,
			"mqtt_topic", options.Flags.MetricsExporterTopic)
	} else {
		log.Info("Prometheus metrics exporter disabled")
	}

	// accountsRegistry tracks the connection status of every external
	// account myhome talks to (Beem, SFR, SMTP, MQTT), surfaced in the UI's
	// accounts panel. Each integration below reports into it at its existing
	// connection/poll point; a disabled integration is marked enabled=false
	// so it reads as "not configured" rather than "failed".
	accountsRegistry := accounts.NewRegistry()

	// Start Beem Energy watcher if enabled
	var beemWatcher *beem.Watcher
	beemEnabled := options.Flags.BeemEmail != "" && options.Flags.BeemPassword != ""
	accountsRegistry.SetEnabled("beem", beemEnabled)
	if beemEnabled {
		log.Info("Starting Beem Energy watcher")
		beemCfg := beem.ClientConfig{
			Email:        options.Flags.BeemEmail,
			Password:     options.Flags.BeemPassword,
			PollInterval: options.Flags.BeemPollInterval,
		}
		beemWatcher = beem.NewWatcher(d.ctx, beemCfg, mc)
		beemWatcher.OnResult = func(err error) { accountsRegistry.Report("beem", err) }
		if err := beemWatcher.Start(d.ctx); err != nil {
			log.Error(err, "Failed to start Beem watcher")
			return err
		}
		log.Info("Beem Energy watcher started")
	} else {
		log.Info("Beem Energy integration disabled")
	}

	// Solar aggregator: sums whatever solar-energy sources are known (today:
	// only Beem) and republishes the total on a retained MQTT topic for
	// Shelly device scripts to consume directly. Generic and additive — no
	// dependency on PoolDeviceID/pool tracking, so it is not gated behind any
	// pool-related flag.
	var solarAgg *SolarAggregator
	if beemWatcher != nil {
		solarAgg = NewSolarAggregator(log.WithName("solar"), mc, options.Flags.SolarStaleAfter,
			newBeemSolarSource(beemWatcher),
			// future: append additional SolarSource adapters here
		)
		solarAgg.Start(d.ctx)
		log.Info("Solar aggregator started", "topic", SolarAvailableTopic, "stale_after", options.Flags.SolarStaleAfter)
	} else {
		log.Info("Solar aggregator disabled: no solar sources configured (Beem credentials absent)")
	}

	// SFR box: the device manager (below) starts a periodic refresh loop via
	// myhomesfr.GetRouter regardless of credentials — auth is skipped
	// internally when username/password are empty. Report status from every
	// refresh attempt; SetStatusReporter must be called before the device
	// manager starts (it triggers the first refresh synchronously).
	sfrEnabled := options.Flags.SFRUsername != "" && options.Flags.SFRPassword != ""
	accountsRegistry.SetEnabled("sfr", sfrEnabled)
	myhomesfr.SetStatusReporter(func(err error) { accountsRegistry.Report("sfr", err) })

	if !disableDeviceManager {
		log.Info("Starting device manager")
		storage, err := storage.NewDeviceStorage(log, "myhome.db")
		if err != nil {
			log.Error(err, "Failed to initialize device storage")
			return err
		}
		defer storage.Close()

		// Create SSE broadcaster for live sensor updates
		sseBroadcaster := ui.NewSSEBroadcaster(log.WithName("sse"))
		// Recorded start time: clients compare it across reconnects to detect a restart.
		sseBroadcaster.SetDaemonInfo(time.Now(), version.GetVersion())

		// Start event service if enabled
		var eventsSvc *events.Service
		var eventsTracker *events.SensorDailyTracker
		var eventsStore *events.Storage

		// noticeSvc and poolNotices are set below (after eventsSvc exists,
		// since both need to call eventsSvc.Record). The broadcast closure
		// below captures the variables themselves, not their values, so it
		// sees the later assignment — by the time any event is actually
		// broadcast, both have long since been wired up.
		var noticeSvc *notice.Service
		var poolNotices *PoolNotices
		broadcastFn := func(e events.Event) {
			sseBroadcaster.BroadcastEvent(e)
			if noticeSvc != nil {
				noticeSvc.OnEvent(d.ctx, e)
			}
			poolNotices.OnEvent(d.ctx, e)
		}

		if options.Flags.EnableEventsService {
			eventsStore, err = events.NewStorage(log.WithName("events"), options.Flags.EventsDBPath)
			if err != nil {
				log.Error(err, "Failed to initialize events storage", "path", options.Flags.EventsDBPath)
				// Non-fatal: continue without event recording
				eventsStore = nil
			} else {
				eventsTracker = events.NewSensorDailyTracker(log.WithName("events"), eventsStore)
				eventsSvc = events.NewService(log.WithName("events"), eventsStore, eventsTracker, broadcastFn, options.Flags.EventsRetention)
				go eventsTracker.Start(d.ctx)
				go eventsSvc.Start(d.ctx)
				log.Info("Events service started", "db", options.Flags.EventsDBPath, "retention", options.Flags.EventsRetention)
				if d.occupancyService != nil {
					d.occupancyService.SetEventRecorder(eventRecorder{events: eventsSvc})
				}
			}
		} else {
			log.Info("Events service disabled")
		}

		// Metrics store (device-health time series). Advisory: a failure to
		// open it is logged and the daemon runs without it (a nil store is a
		// no-op). Nothing writes into it yet; the collector is #706.
		if metricsStore, err := metricsdb.Open(log.WithName("metrics-store"), options.Flags.MetricsDBPath); err != nil {
			log.Error(err, "Metrics store disabled: failed to open", "path", options.Flags.MetricsDBPath)
		} else {
			defer metricsStore.Close()
			go metricsStore.Start(d.ctx, options.Flags.MetricsRetention)
			log.Info("Metrics store started", "db", options.Flags.MetricsDBPath, "retention", options.Flags.MetricsRetention)
		}

		// Start the notice service (curated "notice"-severity events + daily
		// email digest) if enabled. Requires both the events service (to
		// record derived motion notices and query the digest) and the
		// occupancy service (to tell motion-while-absent from routine
		// motion). Degraded mode: if disabled or its dependencies aren't
		// running, every other notice source (pool/garden plans emitted
		// on-device, solar pump notices) still gets recorded as a plain
		// "notice"-severity event — only the motion rule and the email
		// digest are unavailable.
		if options.Flags.EnableNoticeService {
			if eventsSvc == nil {
				log.Info("Notice service disabled: events service is not running")
			} else if d.occupancyService == nil {
				log.Info("Notice service disabled: occupancy service is not running")
			} else {
				accountsRegistry.SetEnabled("smtp", options.Flags.SMTPFrom != "")
				mailer := &reportingMailer{
					Mailer: notify.New(log.WithName("notify"), notify.Config{
						Host:     options.Flags.SMTPHost,
						Port:     options.Flags.SMTPPort,
						Username: options.Flags.SMTPUsername,
						Password: options.Flags.SMTPPassword,
						From:     options.Flags.SMTPFrom,
						To:       options.Flags.SMTPTo,
					}),
					registry: accountsRegistry,
				}
				noticeSvc = notice.NewService(log.WithName("notice"), eventsSvc, d.occupancyService, mailer, notice.Config{
					NightStart: options.Flags.NoticeNightStart,
					NightEnd:   options.Flags.NoticeNightEnd,
					DigestHour: options.Flags.NoticeDigestHour,
				})
				go noticeSvc.Start(d.ctx)
				log.Info("Notice service started",
					"night_start", options.Flags.NoticeNightStart,
					"night_end", options.Flags.NoticeNightEnd,
					"digest_hour", options.Flags.NoticeDigestHour,
					"email_enabled", options.Flags.SMTPFrom != "",
				)
			}
		} else {
			log.Info("Notice service disabled")
		}

		// Record a "pool.turnover_today" notice whenever the pump stops
		// (schedule/manual or solar-triggered pool.pump_stop — solar-driven
		// stops flow through pool-pump.js's own doStop since #405, so there is
		// no separate daemon-emitted solar event to watch for here anymore).
		// Degraded mode: if the pool device can't be reached, NewPoolNotices
		// returns nil and broadcastFn's poolNotices.OnEvent call is then a
		// no-op — pump control itself is entirely unaffected either way.
		if options.Flags.PoolEnabled && options.Flags.PoolDeviceID != "" {
			poolNotices = NewPoolNotices(d.ctx, log.WithName("pool"), eventsSvc, options.Flags.PoolDeviceID)
		}

		// Minimal static identity registry of things that may claim solar
		// energy (today: only the pool pump). Not a live-arbitration engine —
		// see internal/myhome/energy and #401's follow-up "solar router" issue.
		claimerRegistry := energy.NewRegistry()
		if options.Flags.PoolDeviceID != "" {
			claimerRegistry.Register("pool-pump", options.Flags.PoolDeviceID)
		}

		// Start device manager
		d.dm = impl.NewDeviceManager(d.ctx, storage, resolver, mc, sseBroadcaster)
		d.dm.WithEventService(eventsSvc, eventsTracker)
		err = d.dm.Start(d.ctx)
		if err != nil {
			log.Error(err, "Failed to start device manager")
			return err
		}
		log.Info("Started device manager", "manager", d.dm)

		// Attendance (#916): record the access points' Wi-Fi stations.
		startAttendance(d.ctx, log.WithName("attendance"), d.dm, eventsSvc)

		// Start Gen2 NotifyEvent listener
		if eventsSvc != nil && eventsTracker != nil {
			gen2Listener := shellygen2l.NewListener(log.WithName("gen2"), mc, eventsSvc, eventsTracker)
			go gen2Listener.Start(d.ctx)
			log.Info("Gen2 event listener started")
		}

		// Start the main RPC server
		d.rpc, err = myhome.NewServerE(d.ctx, mc, d.dm)
		if err != nil {
			log.Error(err, "Failed to start MyHome RPC service")
			return err
		}

		// Register EventList RPC handler if events service is running
		if eventsStore != nil {
			myhome.RegisterMethodHandler(myhome.EventList, func(ctx context.Context, in any) (any, error) {
				req, ok := in.(*myhome.EventListRequest)
				if !ok {
					return nil, fmt.Errorf("unexpected param type: %T", in)
				}
				q := events.Query{
					DeviceID:  req.DeviceID,
					EventType: req.EventType,
					Severity:  req.Severity,
					Since:     req.Since,
					Limit:     req.Limit,
					Offset:    req.Offset,
				}
				rows, err := eventsStore.Query(ctx, q)
				if err != nil {
					return nil, err
				}
				views := make([]myhome.EventView, len(rows))
				for i, e := range rows {
					views[i] = myhome.EventView{
						ID:         e.ID,
						Ts:         e.Ts,
						ReceivedAt: e.ReceivedAt,
						DeviceID:   e.DeviceID,
						Component:  e.Component,
						Event:      e.Event,
						Severity:   e.Severity,
						Data:       e.Data,
					}
				}
				return &myhome.EventListResponse{Events: views, Total: len(views)}, nil
			})
			log.Info("EventList RPC handler registered")
		}

		// Start electricity pricing publisher if enabled
		if options.Flags.EnableElectricityService {
			log.Info("Starting electricity pricing publisher",
				"cheap_intervals", options.Flags.ElectricityCheapIntervals)
			pricer, err := electricity.NewMultiIntervalPricerFromString(
				options.Flags.ElectricityCheapIntervals,
			)
			if err != nil {
				log.Error(err, "Failed to create electricity pricer — check --cheap-electricity flag")
			} else {
				pub := electricity.NewPublisher(log, pricer, mc)
				go pub.Run(d.ctx)
				log.Info("Electricity pricing publisher started")
			}
		}

		// Resolve weather coordinates via priority chain, then start forecast publisher.
		if options.Flags.DisableWeatherPublisher {
			log.Info("Weather forecast publisher disabled by option (--disable-weather-publisher / weather.disable_publisher)")
		} else {
			lat, lon, source := options.Flags.WeatherLatitude, options.Flags.WeatherLongitude, "config"
			if lat == 0 && lon == 0 {
				lat, lon, source = discoverLocation(d.ctx, log, d.dm)
			}
			if lat != 0 || lon != 0 {
				log.Info("Starting weather forecast publisher", "lat", lat, "lon", lon, "source", source)
				forecaster, err := weather.New(log, lat, lon, mc, storage.DB())
				if err != nil {
					log.Error(err, "Failed to create weather forecaster")
				} else {
					go forecaster.Run(d.ctx)
					log.Info("Weather forecast publisher started")
				}
			} else {
				log.Info("Weather forecast publisher disabled: no location available")
			}
		}

		// Register Rooms RPC methods if enabled; also start iCal agenda publisher
		if options.Flags.EnableTemperatureService {
			log.Info("Initializing rooms RPC methods")

			roomsStorage, err := rooms.NewStorage(log, storage.DB())
			if err != nil {
				log.Error(err, "Failed to initialize rooms storage")
				return err
			}

			roomsSvc := rooms.NewService(d.ctx, log, mc, roomsStorage)
			roomsSvc.RegisterHandlers()

			// Start iCal agenda fetcher — polls room iCal URLs and publishes busy slots
			icalFetcher, err := ical.New(log, mc, storage.DB())
			if err != nil {
				log.Error(err, "Failed to create iCal fetcher")
			} else {
				go icalFetcher.Run(d.ctx, func() map[string]string {
					roomMap, err := roomsStorage.ListRooms()
					if err != nil {
						log.Error(err, "Failed to list rooms for iCal refresh")
						return nil
					}
					urls := make(map[string]string, len(roomMap))
					for id, r := range roomMap {
						urls[id] = r.ICalURL
					}
					return urls
				})
				log.Info("iCal agenda fetcher started")
			}

			// Register room.setup RPC backed by the device manager
			if d.dm != nil {
				rooms.RegisterSetupHandler(func(ctx context.Context, roomID string) (*myhome.RoomSetupResult, error) {
					return d.dm.SetupRoom(ctx, roomID)
				})
			}

			// Run initial room setup + daily refresh
			go func() {
				if d.dm != nil {
					d.dm.SetupAllRooms(d.ctx)
				}

				ticker := time.NewTicker(24 * time.Hour)
				defer ticker.Stop()
				for {
					select {
					case <-d.ctx.Done():
						return
					case <-ticker.C:
						if d.dm != nil {
							d.dm.SetupAllRooms(d.ctx)
						}
					}
				}
			}()

			log.Info("Rooms RPC methods registered")
		} else {
			// Temperature service disabled (e.g. a read-only side instance
			// fed by `ctl db import`): still serve the room and schedule RPCs
			// from the local database so imported data lands and the UI can
			// read it, but with no MQTT client, no iCal agenda publisher, no
			// room setup and no initial/daily SetupAllRooms. Nothing is
			// published and nothing is written toward a device.
			roomsStorage, err := rooms.NewStorage(log, storage.DB())
			if err != nil {
				log.Error(err, "Failed to initialize rooms storage")
				return err
			}
			rooms.NewDataService(log, roomsStorage).RegisterHandlers()
			log.Info("Rooms data RPC methods registered (temperature service disabled: no publishing)")
		}

		// Register the fetch-and-transform proxy (#465). Always registered —
		// like the Pool/Solar RPC handlers below, there is nothing to
		// disable: with zero subscriptions it is an idle MQTT subscriber and
		// an empty fetch.list.
		log.Info("Initializing fetch-and-transform proxy")
		fetchStorage, err := fetchproxy.NewStorage(log, storage.DB())
		if err != nil {
			log.Error(err, "Failed to initialize fetch-and-transform proxy storage")
			return err
		}
		fetchService := fetchproxy.NewService(d.ctx, log, mc, fetchStorage)
		fetchService.RegisterHandlers()
		log.Info("Fetch-and-transform proxy RPC methods registered")

		// Register the robot vacuum service (#606). The vacuum.* methods are
		// always registered; the robot connection starts only when
		// MYHOME_VACUUM_BLID and MYHOME_VACUUM_PASSWORD are set (#626), and
		// without them vacuum.list is empty. The robot accepts a single local
		// client, so only one daemon instance should be configured with it.
		vacuumStorage, err := vacuum.NewStorage(log, storage.DB())
		if err != nil {
			log.Error(err, "Failed to initialize vacuum storage")
			return err
		}
		vacuumCfg := vacuumConfig()
		if !vacuumCfg.Enabled() {
			log.Info("Robot vacuum integration disabled (MYHOME_VACUUM_BLID / MYHOME_VACUUM_PASSWORD not set)")
		}
		if vacuumCfg.Bridge {
			// The MQTT bridge (#782), on by default (MYHOME_VACUUM_BRIDGE=false turns it off).
			vacuumCfg.MQTT, vacuumCfg.Instance = mc, myhome.InstanceName
		}
		vacuumService, err := vacuum.NewService(d.ctx, log, vacuumStorage, vacuumCfg)
		if err != nil {
			log.Error(err, "Failed to start vacuum service")
			return err
		}
		if eventsSvc != nil {
			vacuumService.SetEventRecorder(eventRecorder{events: eventsSvc})
		}
		// Agenda dry run (#917): record what the agenda would do on the away signal.
		if err := vacuumService.WatchAway(d.ctx, mc, occupancy.AwayTopic); err != nil {
			log.Error(err, "Vacuum agenda dry run: failed to watch the away signal")
		}
		vacuumService.RegisterHandlers()

		// Drive sync status (#834): the homedrive agent publishes one retained
		// status document per host/user; the cache keeps the last of each (and
		// persists them in myhome.db) and feeds the System status sheet. The
		// subscription is queued until mc.Start(). Read-only: nothing is
		// published back to homedrive.
		var driveCache *homedrive.Cache
		if driveStore, err := homedrive.NewStore(storage.DB()); err != nil {
			// Not fatal: the panel works from memory, a restart just forgets dead instances.
			log.Error(err, "Failed to initialize homedrive storage, running without persistence")
			driveCache = homedrive.NewCache(homedrive.Config{Log: log})
		} else {
			driveCache = homedrive.NewCache(homedrive.Config{Log: log, Store: driveStore})
		}
		if err := mc.SubscribeWithHandler(d.ctx, homedrive.TopicFilter, 16, "homedrive/status", driveCache.HandleMessage); err != nil {
			log.Error(err, "Failed to subscribe to homedrive status", "topic", homedrive.TopicFilter)
		}
		// Drive sync alerts (#835): the homedrive rules (R1 to R8) run on the shared alert core
		// (#845) and publish alert documents on <instance>/alert/<rule>/<key> (#843, QoS 1, not
		// retained). Channel-independent: delivery (#714) subscribes; this only produces. Built here,
		// before the cache's prune, which must know which instances have an open alert; started only
		// after mc.Start(). Not fatal if the state is unusable, but reported in Accounts.
		var driveProducer *homedrive.Producer
		accountsRegistry.SetEnabled("homedrive-alerts", true)
		if alertStore, err := alert.NewStore(storage.DB()); err != nil {
			log.Error(err, "Failed to initialize alert state, homedrive alerts disabled")
			accountsRegistry.Report("homedrive-alerts", fmt.Errorf("alerts disabled: %w", err))
		} else if alertEval, err := alert.NewEvaluator(d.ctx, log.WithName("alert"), alert.NewMQTTPublisher(mc, myhome.InstanceName), alertStore); err != nil {
			log.Error(err, "Failed to start the alert evaluator, homedrive alerts disabled")
			accountsRegistry.Report("homedrive-alerts", fmt.Errorf("alerts disabled: %w", err))
		} else {
			driveProducer = homedrive.NewProducer(log, driveCache, alertEval, nil)
			accountsRegistry.Report("homedrive-alerts", nil)
		}
		alertDone := make(chan struct{})
		driveDone := make(chan struct{})
		go func() { driveCache.Run(d.ctx); close(driveDone) }()
		defer func() {
			// Let the shutdown flush finish before the deferred storage.Close().
			select {
			case <-driveDone:
			case <-time.After(2 * time.Second):
			}
			// Same for the alert producer: a tick must not persist into a closed storage.
			select {
			case <-alertDone:
			case <-time.After(2 * time.Second):
			}
		}()

		// Register Occupancy RPC methods if enabled
		if options.Flags.EnableOccupancyService && d.occupancyService != nil {
			log.Info("Registering occupancy RPC methods")

			// Create and register occupancy RPC handler
			occupancyHandler := occupancy.NewRPCHandler(log, d.occupancyService)
			occupancyHandler.RegisterHandlers()

			log.Info("Occupancy RPC methods registered")
		}

		// Register Pool RPC methods (turnover rate + water-supply status for
		// the UI and `ctl pool status`). Always registered — the signature
		// exists regardless of pool tracking; handleGetStatus itself returns
		// a clear error if poolNotices is nil (pool disabled/unreachable).
		poolRPCHandler := NewPoolRPCHandler(log, poolNotices, options.Flags.PoolEnabled && options.Flags.PoolDeviceID != "")
		// Set the device id whether or not dm exists, so "enabled, unknown"
		// stays distinct from "disabled" in pool.snapshot.
		var poolWater func(context.Context) *bool
		if d.dm != nil {
			poolWater = cachedWaterSupply(d.dm, options.Flags.PoolDeviceID)
		}
		poolRPCHandler.WithSnapshotSource(options.Flags.PoolDeviceID, poolWater)
		poolRPCHandler.RegisterHandlers()

		// Register Solar RPC methods (static energy-claimers registry).
		// Always registered — claimerRegistry may simply be empty when no
		// pool device is configured.
		solarRPCHandler := NewSolarRPCHandler(log, claimerRegistry, poolNotices)
		solarRPCHandler.RegisterHandlers()

		// Publish a hostname for the DeviceManager host: myhome.local
		if !options.Flags.NoMdnsPublish {
			resolver.WithLocalName(d.ctx, myhome.MYHOME_HOSTNAME)
		} else {
			log.Info("Skipping mDNS hostname publishing (--no-mdns-publish)")
		}

		// Explicitly connect MQTT client to trigger OnConnect callback
		// This processes all pending subscriptions before HTTP server starts
		log.Info("Connecting MQTT client (all subscriptions queued)")
		if err := mc.Start(); err != nil {
			log.Error(err, "Failed to connect MQTT client")
			return err
		}
		log.Info("MQTT client connected - subscriptions active")
		accountsRegistry.SetEnabled("mqtt", true)
		accountsRegistry.Report("mqtt", nil)

		// Start the homedrive alert producer now that the broker is up (the contract's wiring rule).
		if driveProducer != nil {
			go func() { driveProducer.Run(d.ctx); close(alertDone) }()
		} else {
			close(alertDone)
		}

		// Subscribe to $SYS topics for monitoring (after connection to avoid early connection)
		// Use large buffer (256) because broker publishes 15-20+ $SYS topics in rapid bursts every 30s
		log.Info("Subscribing to $SYS/clients/# topics for broker monitoring")
		err = mc.SubscribeWithHandler(d.ctx, "$SYS/clients/#", 256, "MqttClient/sys/clients", func(topic string, payload []byte, subscriber string) error {
			// Use V(1) to reduce log volume - $SYS topics are published frequently
			log.V(1).Info("Received on $SYS/clients/#", "topic", topic, "payload", string(payload))
			return nil
		})
		if err != nil {
			log.Error(err, "Failed to subscribe to $SYS topics")
			// Don't fail initialization - $SYS subscription is optional
		} else {
			log.Info("Successfully subscribed to $SYS topics")
		}

		// Start UI & reverse HTTP proxy
		// Pass the live device manager (not raw storage) so the dashboard sees
		// each device's in-memory Impl/Status rather than a DB snapshot with no
		// live state attached.
		if err := ui.Start(d.ctx, log.WithName("server"), options.Flags.UiPort, resolver, d.dm, mc, sseBroadcaster, eventsSvc, options.Flags.RemoteProxy, accountsRegistry, storage.DB()); err != nil {
			log.Error(err, "Failed to start UI server")
			return err
		}

	} else {
		log.Info("Device manager disabled")
	}

	log.Info("Running")

	// Start periodic MQTT connection status monitoring if enabled
	if options.Flags.MqttBrokerClientLogInterval > 0 {
		go func(ctx context.Context) {
			log := logr.FromContextOrDiscard(ctx)
			ticker := time.NewTicker(options.Flags.MqttBrokerClientLogInterval)
			defer ticker.Stop()

			log.Info("Starting MQTT connection status monitoring", "interval", options.Flags.MqttBrokerClientLogInterval)

			for {
				select {
				case <-ctx.Done():
					log.Info("Stopping MQTT connection status monitoring")
					return
				case <-ticker.C:
					// Log MQTT connection status
					if mc != nil {
						connected := mc.IsConnected()
						log.Info("MQTT client connection status", "connected", connected, "client_id", mc.Id())
						var reportErr error
						if !connected {
							reportErr = fmt.Errorf("mqtt client disconnected")
						}
						accountsRegistry.Report("mqtt", reportErr)
					}
				}
			}
		}(logr.NewContext(d.ctx, log.WithName("Mqtt.ClientMonitor")))
	} else {
		log.Info("MQTT connection status monitoring disabled")
	}

	// Create a channel to handle OS signals
	done := make(chan struct{})
	go func() {
		<-d.ctx.Done()
		close(done)
	}()

	// Wait for context cancellation
	<-done
	log.Info("Shutting down")
	return nil
}
