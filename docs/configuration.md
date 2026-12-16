# MyHome Configuration Guide

## Overview

MyHome uses a hierarchical configuration system with three levels of precedence:

1. **Command-line flags** (highest priority)
2. **Environment variables** (middle priority)
3. **Configuration file** (lowest priority)

This allows flexible deployment scenarios from development to production.

## Configuration File

### Location

MyHome searches for `myhome.yaml` in the following locations (in order):

1. `.` (current directory)
2. `/etc/myhome/`
3. `$HOME/.myhome/`

The first file found is used.

### Format

Configuration uses YAML format with two main sections:

- `daemon`: Daemon runtime configuration
- `temperatures`: Temperature service configuration

## Daemon Configuration

### Complete Example

```yaml
daemon:
  # MQTT Broker Configuration
  mqtt_broker: ""  # Empty = use embedded broker
  
  # Timeouts and Intervals
  mdns_timeout: 7s
  mqtt_timeout: 14s
  mqtt_grace: 2s
  refresh_interval: 1m
  mqtt_watchdog_interval: 30s
  mqtt_watchdog_max_failures: 3
  mqtt_reconnect_interval: 2h
  mqtt_broker_client_log_interval: 2m
  mqtt_broker_client_writes_pending: 0  # 0 = Mochi default (8192)
  reconcile_interval: 1h
  
  # MyHome Ports
  ui_port: 6080
  
  # Service Enablement
  enable_gen1_proxy: false
  enable_occupancy_service: false
  occupancy_away_after: 15m
  enable_temperature_service: false
  
  # Device Manager
  disable_device_manager: false
  
  # Event Logging
  events_dir: ""
```

### Configuration Options

#### MQTT Broker

**`mqtt_broker`** (string, default: `""`)
- MQTT broker URL for device communication
- Empty string = use embedded broker (auto-discovered)
- Example: `"mqtt://192.168.1.100:1883"`
- Flag: `--mqtt-broker` or `-B`
- Env: `MYHOME_DAEMON_MQTT_BROKER`

#### Timeouts and Intervals

**`mdns_timeout`** (duration, default: `7s`)
- Timeout for mDNS lookups
- Flag: `--mdns-timeout` or `-M`
- Env: `MYHOME_DAEMON_MDNS_TIMEOUT`

**`mqtt_timeout`** (duration, default: `14s`)
- Timeout for MQTT operations
- Flag: `--mqtt-timeout` or `-T`
- Env: `MYHOME_DAEMON_MQTT_TIMEOUT`

**`mqtt_grace`** (duration, default: `2s`)
- MQTT disconnection grace period
- Flag: `--mqtt-grace` or `-G`
- Env: `MYHOME_DAEMON_MQTT_GRACE`

**`refresh_interval`** (duration, default: `1m`)
- Known devices refresh interval
- Flag: `--refresh-interval` or `-R`
- Env: `MYHOME_DAEMON_REFRESH_INTERVAL`

**`mqtt_watchdog_interval`** (duration, default: `30s`)
- MQTT watchdog check interval
- Flag: `--mqtt-watchdog-interval` or `-W`
- Env: `MYHOME_DAEMON_MQTT_WATCHDOG_INTERVAL`

**`mqtt_watchdog_max_failures`** (int, default: `3`)
- Max consecutive failures before restart
- Flag: `--mqtt-watchdog-max-failures` or `-F`
- Env: `MYHOME_DAEMON_MQTT_WATCHDOG_MAX_FAILURES`

**`mqtt_reconnect_interval`** (duration, default: `2h`)
- Interval for periodic MQTT reconnection to refresh retained messages
- Useful after suspend/resume cycles to ensure latest device states
- Set to `0` to disable periodic reconnection
- Flag: `--mqtt-reconnect-interval`
- Env: `MYHOME_DAEMON_MQTT_RECONNECT_INTERVAL`

**`mqtt_broker_client_log_interval`** (duration, default: `2m`)
- Interval for logging MQTT broker connected clients
- Set to `0` to disable
- Flag: `--mqtt-broker-client-log-interval`
- Env: `MYHOME_DAEMON_MQTT_BROKER_CLIENT_LOG_INTERVAL`

**`mqtt.broker`** (advanced block, embedded broker only)
- Maps onto Mochi's `Options` struct. Keys are matched to Go field names ignoring case and underscores, so the usual snake_case spelling works (`capabilities.maximum_client_writes_pending`, `sys_topic_resend_interval`, `inline_client`); the older all-lowercase spelling (`maximumclientwritespending`) keeps working.
- A key that matches no field (typo, wrong nesting) is ignored but logged as a `WARNING: ignoring unknown key in mqtt.broker config` line naming the key. Nested keys are reported under the Go name of their parent, e.g. `mqtt.broker.Capabilities.maximum_client_writes_pnding`.
- Example: `mqtt: { broker: { capabilities: { maximum_client_writes_pending: 8192 } } }`

**`mqtt_broker_client_writes_pending`** (int, default: `0`)
- Embedded broker only: how many outbound messages may be queued per connected client before the broker drops further ones (a dropped QoS 1 message is not retried). `0` means Mochi's default (8192; about 64 KB of queue per client). Negative values are rejected at startup.
- A drop is logged at error level (the only level always shown), at most once per client per minute with a count, and the periodic client log (`mqtt_broker_client_log_interval`) shows the broker's `messages_dropped` total.
- Precedence: a value greater than 0 here (flag, env or `daemon.*` key; flag wins over env/config) overrides `capabilities.maximum_client_writes_pending` of the advanced `mqtt.broker` block (see below for how its keys are matched). With `0`, the `mqtt.broker` block value is used if set, otherwise Mochi's default. A non-positive value in the `mqtt.broker` block is replaced by Mochi's default.
- Flag: `--mqtt-broker-client-writes-pending`
- Env: `MYHOME_DAEMON_MQTT_BROKER_CLIENT_WRITES_PENDING`

**`reconcile_interval`** (duration, default: `1h`)
- Interval for re-applying the canonical MQTT broker address, NTP server, and Matter-disabled setting to every known Gen2+ device, over HTTP. Self-healing safety net against config drift (e.g. a device ending up with the wrong MQTT broker). Never touches device name, WiFi, or scripts.
- Set to `0` to disable
- Flag: `--reconcile-interval`
- Env: `MYHOME_DAEMON_RECONCILE_INTERVAL`

#### Service Ports

**`ui_port`** (int, default: `6080`)
- UI listen port
- Flag: `--ui-port` or `-u`
- Env: `MYHOME_DAEMON_UI_PORT`

**`remote_proxy`** (string, default: `""`)
- Forward all `/devices/...` HTTP requests to a remote myhome daemon instead of connecting to devices directly. Useful when running a local myhome instance that reaches the home network via SSH port-forwarding and cannot dial device IPs directly.
- Example: `http://home-pi:6080` or `http://localhost:6081` (when `ssh -L 6081:localhost:6080 home-pi`)
- Flag: `--remote-proxy`
- Env: `MYHOME_DAEMON_REMOTE_PROXY`

#### Service Enablement

**`enable_gen1_proxy`** (bool, default: auto)
- Enable Gen1 HTTP->MQTT proxy
- Auto-enabled when using embedded broker
- Flag: `--enable-gen1-proxy` / `--disable-gen1-proxy`
- Env: `MYHOME_DAEMON_ENABLE_GEN1_PROXY`

**`enable_occupancy_service`** (bool, default: auto)
- Enable occupancy detection service (port 8889)
- Auto-enabled when using embedded broker
- Flag: `--enable-occupancy-service` / `--disable-occupancy-service`
- Env: `MYHOME_DAEMON_ENABLE_OCCUPANCY_SERVICE`

**`occupancy_away_after`** (duration, default: `15m`)
- Time with no Shelly input change and no household phone seen on the LAN before the house is considered **away**
- Published retained on `myhome/occupancy/away` (`{"away":bool,"reason":"input|mobile|timeout"}`) and recorded as `occupancy.away_changed` in `events.db`
- Separate from the 12 h occupancy window used by the notice service; the robot vacuum records what its agenda would do on it (dry run, #917) and never starts on it yet
- With no household phone configured, the house is never away
- Set to `0` to disable the away signal
- Flag: `--occupancy-away-after`
- Env: `MYHOME_DAEMON_OCCUPANCY_AWAY_AFTER`

**`enable_temperature_service`** (bool, default: auto)
- Enable temperature scheduling service (port 8890)
- Auto-enabled when using embedded broker
- Requires `temperatures` section in config
- Flag: `--enable-temperature-service` / `--disable-temperature-service`
- Env: `MYHOME_DAEMON_ENABLE_TEMPERATURE_SERVICE`

**`enable_electricity_service`** (bool, default: auto)
- Enable the electricity pricing MQTT publisher (`myhome/electricity/status`)
- Auto-enabled with device manager; publishes retained every 15 minutes
- Flag: `--enable-electricity-service` / `--disable-electricity-service`
- Env: `MYHOME_DAEMON_ENABLE_ELECTRICITY_SERVICE`

#### Device Manager

**`disable_device_manager`** (bool, default: `false`)
- Disable the device manager
- Flag: `--disable-device-manager` or `-D`
- Env: `MYHOME_DAEMON_DISABLE_DEVICE_MANAGER`

#### Event Logging

**`events_dir`** (string, default: `""`)
- Directory to write received MQTT events as JSON files
- Empty = disabled
- Flag: `--events-dir` or `-E`
- Env: `MYHOME_DAEMON_EVENTS_DIR`

## Metrics Store Configuration

The metrics store (`metrics.db`) keeps device-health values over time, separate from the event log: `events.db` records what happened, `metrics.db` records values. Samples are buffered and written once a minute in one transaction. If the store cannot be opened, the daemon logs the error and runs without it; it never blocks startup or device control.

### Example

```yaml
metrics_store:
  db: metrics.db      # path to the metrics SQLite database
  retention: 168h     # samples older than this are deleted (default 7 days)
```

### Options

**`db`** (string, default: `metrics.db`)
- Path to the metrics SQLite database file; a relative name is resolved against the working directory. The parent directory of an absolute path is created if missing
- Flag: `--metrics-db`
- Env: `MYHOME_METRICS_STORE_DB`

**`retention`** (duration, default: `168h`)
- How long samples are kept (7 days by default)
- Purge runs at startup and then hourly, deleting one hour of data per statement
- Set to `0` to disable purging
- Flag: `--metrics-retention`
- Env: `MYHOME_METRICS_STORE_RETENTION`

## Events Configuration

The event log service records every meaningful state-change event from all devices to a dedicated SQLite database, with optional auto-purge and live CLI tailing.

### Example

```yaml
events:
  db: ~/.myhome/events.db    # path to events SQLite database (separate from devices.db)
  retention: 2160h           # auto-purge threshold; events older than this are deleted (default 90 days)
  enabled: true              # set false to disable event recording entirely
```

### Options

**`db`** (string, default: `~/.myhome/events.db`)
- Path to the events SQLite database file
- Kept separate from `devices.db` to allow independent backup and rotation
- Flag: `--events-db`
- Env: `MYHOME_EVENTS_DB`

**`retention`** (duration, default: `2160h`)
- How long events are kept before automatic deletion (90 days by default)
- Purge runs hourly; only the `events` table is purged (sensor daily stats are kept indefinitely)
- Set to `0` to disable automatic purging
- Flag: `--events-retention`
- Env: `MYHOME_EVENTS_RETENTION`

**`enabled`** (bool, default: `true`)
- Set to `false` to disable the event recording service entirely
- Flag: `--enable-events-service` / `--disable-events-service`
- Env: `MYHOME_EVENTS_ENABLED`

### CLI Commands

#### `myhome ctl events list`

Query historical events from the database.

```
myhome ctl events list
    [--device <id|name|mac>]   filter by device
    [--type <event-prefix>]    e.g. "switch" matches switch.on + switch.off
    [--severity <level>]       alarm|warn|info|debug
    [--since <duration>]       e.g. 24h, 7d (default: 24h)
    [--limit <n>]              max rows (default: 100)
    [--json]                   machine-readable output
```

#### `myhome ctl events follow`

Tail live events via SSE stream (real-time output).

```
myhome ctl events follow
    [--device <id|name|mac>]   filter by device
    [--type <event-prefix>]    filter by event type prefix
    [--severity <level>]       default: info+warn+alarm
```

#### `myhome ctl events clear`

Delete events from the database.

```
myhome ctl events clear
    [--before <RFC3339 | duration>]   default: retention threshold
    [--dry-run]                       show what would be deleted without deleting
```

## Temperature Configuration

### Example

```yaml
temperatures:
  port: 8890
  rooms:
    living-room:
      name: "Living Room"
      comfort_temp: 21.0
      eco_temp: 17.0
      schedule:
        weekday: ["06:00-23:00"]
        weekend: ["08:00-23:00"]
```

### Philosophy

**Eco is the default** - only define comfort hours (when you want higher temperature).

### Options

**`port`** (int, default: `8890`)
- HTTP server port for temperature API

**`rooms`** (map)
- Room configurations keyed by room ID

#### Room Configuration

**`name`** (string)
- Human-readable room name

**`comfort_temp`** (float)
- Temperature setpoint during comfort hours (°C)

**`eco_temp`** (float)
- Temperature setpoint outside comfort hours (°C)

**`schedule.weekday`** (array of strings)
- Comfort hours on weekdays (Mon-Fri)
- Format: `["HH:MM-HH:MM"]`
- Multiple ranges supported: `["06:00-08:00", "20:00-23:00"]`
- Empty array `[]` = always eco

**`schedule.weekend`** (array of strings)
- Comfort hours on weekends (Sat-Sun)
- Same format as weekday

## Day Plan

The day plan (#946, epic #941) gives the day type of the house and of each room for today and the next 7 days. Heating works on days, not minutes: the plan is the day-scale input that #947 wires into the heaters. It runs with the temperature service (`enable_temperature_service`).

Inputs, highest priority first:

1. **House away calendar** (optional): a day covered entirely by one of its events is `away` for the house and every room. A departure evening or a return morning is not a whole day and keeps its weekday type.
2. **Room booking calendars**: each room's existing `ical_url` (set with `temperature.set`). A whole-day event (an all-day event, or a timed one running from midnight to midnight) makes that room `home-office` that day; the rest of the house keeps its weekday type. A timed booking (for example 09:00-17:00) does **not** make the room `home-office`: it stays an agenda slot on `myhome/rooms/<id>/agenda` and does not change the day type.
3. **Weekday defaults** (`temperature.setweekdaydefault`), else `day-off` on Saturday and Sunday and `work-day` otherwise.

The day types are `work-day`, `day-off`, `away` and `home-office`. All four are accepted by `temperature.setweekdaydefault`, `temperature.setkindschedule` and the matching `ctl temperature` commands. Heaters start reading the plan with #947.

Output: retained JSON on `myhome/dayplan`, and the RPC verb `dayplan.get` returns the same document. Each day carries the input that decided it (`away-calendar`, `booking-calendar`, `weekday-default`), and each calendar reports `ok`, `last_success` and the last error, never its URL.

Internet-optional: each fetch is bounded by `dayplan.fetch_timeout`. A failed fetch keeps that calendar's last good dates (31 days ahead, kept in `myhome.db`, so they survive a restart). A calendar that has never been fetched contributes nothing, and its days follow the weekday defaults. Recurrence rules (`RRULE`) are not expanded: only the first occurrence of a recurring event counts (follow-up: #966).

| Key | Environment | Default | Meaning |
|---|---|---|---|
| `dayplan.away_ical_url` | `MYHOME_DAYPLAN_AWAY_ICAL_URL` | empty (no away calendar) | Private iCal address of the house away calendar. It is a secret: set it in `.env` only, never in the config file or on the command line |
| `dayplan.refresh` | `MYHOME_DAYPLAN_REFRESH` | `1h` | How often the calendars are fetched and the plan published; it is also republished just after midnight |
| `dayplan.fetch_timeout` | `MYHOME_DAYPLAN_FETCH_TIMEOUT` | `30s` | Timeout of one calendar fetch |

None of these is a command-line flag.

## Usage Examples

### 1. Development (config file)

```yaml
# myhome.yaml
daemon:
  mqtt_broker: ""  # Use embedded broker
  enable_temperature_service: true
  
temperatures:
  port: 8890
  rooms:
    living-room:
      name: "Living Room"
      comfort_temp: 21.0
      eco_temp: 17.0
      schedule:
        weekday: ["06:00-23:00"]
        weekend: ["08:00-23:00"]
```

```bash
myhome daemon run
```

### 2. Production (config file + flags)

```yaml
# /etc/myhome/myhome.yaml
daemon:
  mqtt_broker: "mqtt://mqtt.local:1883"
  mqtt_timeout: 30s
  enable_temperature_service: true
  
temperatures:
  port: 8890
  rooms:
    # ... room configs
```

```bash
# Override specific settings with flags
myhome daemon run --mqtt-timeout 60s --proxy-port 8080
```

### 3. Container/Cloud (environment variables)

```bash
# No config file needed
export MYHOME_DAEMON_MQTT_BROKER="mqtt://mqtt.svc.cluster.local:1883"
export MYHOME_DAEMON_MQTT_TIMEOUT="30s"
export MYHOME_DAEMON_ENABLE_TEMPERATURE_SERVICE="true"
export MYHOME_TEMPERATURES_PORT="8890"

myhome daemon run
```

### 4. Hybrid (all three)

```yaml
# myhome.yaml - base configuration
daemon:
  mqtt_broker: "mqtt://mqtt.local:1883"
  mqtt_timeout: 14s
```

```bash
# Environment variable override
export MYHOME_DAEMON_MQTT_TIMEOUT="30s"

# Command-line flag override (highest priority)
myhome daemon run --mqtt-timeout 60s
# Result: mqtt_timeout = 60s (from flag)
```

## Precedence Rules

When the same setting is specified in multiple places:

1. **Command-line flag** wins (if specified)
2. **Environment variable** wins (if flag not specified)
3. **Config file** wins (if neither flag nor env var specified)
4. **Default value** used (if nothing specified)

### Example

```yaml
# myhome.yaml
daemon:
  mqtt_timeout: 14s
```

```bash
export MYHOME_DAEMON_MQTT_TIMEOUT="30s"
myhome daemon run --mqtt-timeout 60s
```

**Result**: `mqtt_timeout = 60s` (flag wins)

```bash
export MYHOME_DAEMON_MQTT_TIMEOUT="30s"
myhome daemon run
```

**Result**: `mqtt_timeout = 30s` (env var wins over config file)

```bash
myhome daemon run
```

**Result**: `mqtt_timeout = 14s` (from config file)

```bash
# No config file
myhome daemon run
```

**Result**: `mqtt_timeout = 14s` (default value)

## Duration Format

Durations use Go's duration format:

- `s` = seconds (e.g., `30s`)
- `m` = minutes (e.g., `5m`)
- `h` = hours (e.g., `2h`)
- Combined: `1h30m`, `2m30s`

## Environment Variable Naming

Environment variables follow this pattern:

```
MYHOME_<SECTION>_<KEY>
```

Examples:
- `daemon.mqtt_broker` → `MYHOME_DAEMON_MQTT_BROKER`
- `daemon.mqtt_timeout` → `MYHOME_DAEMON_MQTT_TIMEOUT`
- `temperatures.port` → `MYHOME_TEMPERATURES_PORT`

**Note**: Nested keys use underscores, not dots.

**Credentials on the Debian package**: `dpkg-reconfigure myhome` (or an install/upgrade from a terminal) prompts for the secrets stored in `/var/lib/myhome/.env`; answering a password prompt with a blank keeps the current value. To clear a secret, clear its email/username/From address (Beem, SFR, SMTP, robot BLID, iRobot account), which disables that integration and drops its password. The SMTP password is optional: with a From address and no stored password, an empty answer is accepted (a relay that needs no login); the other passwords are required until set.

## Validation

The daemon validates configuration on startup:

- Duration values must be valid Go durations
- Port numbers must be in range 1-65535
- Boolean values must be `true` or `false`
- Required fields (like room names) must be present

Invalid configuration will cause startup failure with a descriptive error message.

## Best Practices

### Development
- Use config file in current directory
- Enable all services for testing
- Use embedded broker

### Production
- Use `/etc/myhome/myhome.yaml`
- Specify external MQTT broker
- Use environment variables for secrets
- Override with flags for temporary changes

### Containers
- Use environment variables primarily
- Mount config file for complex settings
- Use secrets management for sensitive data

### Testing
- Use separate config files per environment
- Override with flags for quick tests
- Use `--events-dir` for debugging

## Troubleshooting

### Config file not found

```bash
myhome daemon run
# Output: No config file found, using defaults and flags
```

**Solution**: Create `myhome.yaml` in current directory or specify path.

### Config file found but ignored

Check precedence - flags and environment variables override config file.

```bash
# See what config file is loaded
myhome daemon run
# Output: Loaded config from: /path/to/myhome.yaml
```

### Environment variables not working

Ensure correct naming:
- Prefix: `MYHOME_`
- Section: `DAEMON_` or `TEMPERATURES_`
- Key: uppercase with underscores

```bash
# Wrong
export MYHOME_MQTT_BROKER="..."

# Correct
export MYHOME_DAEMON_MQTT_BROKER="..."
```

### Service not starting

Check that service is enabled:

```yaml
daemon:
  enable_temperature_service: true
```

Or use flag:

```bash
myhome daemon run --enable-temperature-service
```

## Electricity Pricing Configuration

Controls the electricity pricing publisher. The publisher broadcasts a retained MQTT message to
`myhome/electricity/status` every 15 minutes so heater scripts can decide whether to run.

### `Pricer` interface

Electricity pricing is implemented behind a `Pricer` interface with two methods:

- `IsCheapNow(ctx, horizonHours int) bool` — returns `true` if electricity is cheap right now **or** will be cheap within the next `horizonHours` hours (used by heater scripts for pre-heating decisions).
- `UntilEpoch(now time.Time) int64` — returns the Unix timestamp when the current period (cheap or expensive) ends. If multiple windows overlap, returns the earliest end time.

The current implementation is `MultiIntervalPricer`: one or more fixed daily time windows. See below for ENEDIS-specific mapping.

### Configuration key (`electricity.*`)

**`cheap_intervals`** (string, default: `"23:15-07:15"`)
- One or more cheap electricity windows in `HH:MM-HH:MM` format, comma-separated
- Each window may cross midnight (e.g., `23:15-07:15`)
- Flag: `--cheap-electricity=HH:MM-HH:MM[,HH:MM-HH:MM]`
- Env: `MYHOME_ELECTRICITY_CHEAP_INTERVALS`

### Example

Single window (ENEDIS Heures Creuses — see below):

```yaml
electricity:
  cheap_intervals: "23:15-07:15"
```

Two windows (night tariff + midday surplus):

```yaml
electricity:
  cheap_intervals: "23:15-07:15,12:00-14:00"
```

Or via flag:

```bash
myhome daemon run --cheap-electricity=23:15-07:15
myhome daemon run --cheap-electricity=23:15-07:15,12:00-14:00
```

### ENEDIS tariff mapping (France)

**Heures Creuses** (off-peak hours contract) — configurable static windows, typically:

```yaml
electricity:
  cheap_intervals: "22:00-06:00"  # adjust to your meter's programmed window
```

**Tempo contract** (Blue/White/Red day types with a published next-day colour API) requires a dynamic implementation that calls the ENEDIS API. This is not yet implemented — tracked in [#236](https://github.com/asnowfix/home-automation/issues/236).

### MQTT payload

Topic: `myhome/electricity/status` (retained, QoS 1)

```json
{"cheap": true, "until_epoch": 1234567890}
```

- `cheap`: `true` if the current time is within any cheap window
- `until_epoch`: Unix timestamp when the current period (cheap or expensive) ends

## Weather Forecast Configuration

The daemon fetches hourly temperature forecasts from [Open-Meteo](https://open-meteo.com/) (no API key required) every 6 hours and publishes a 4-slot distilled payload to MQTT. Device scripts subscribe and use the data to decide whether to pre-heat.

| Key | Env var | Flag | Default | Description |
|-----|---------|------|---------|-------------|
| `weather.disable_publisher` | `MYHOME_WEATHER_DISABLE_PUBLISHER` | `--disable-weather-publisher` | `false` | Never start the forecast publisher, whatever location resolves. For a read-only side daemon sharing the home broker, so it cannot overwrite the retained `myhome/weather/forecast` (#700). The log says "disabled by option", distinct from "disabled: no location available" |

## Beem Energy

Integration is enabled automatically when both `beem.email` and `beem.password` are set and non-empty. There is no separate enable flag.

| Key | Env var | Default | Description |
|-----|---------|---------|-------------|
| `beem.email` | `MYHOME_BEEM_EMAIL` | — | Beem Energy account email |
| `beem.password` | `MYHOME_BEEM_PASSWORD` | — | Beem Energy account password |
| `beem.poll_interval` | — | `60s` | How often to poll the Beem REST API (config file only) |

## Solar Aggregator

The daemon sums the last-known reading from every known solar-energy source (today: only Beem) and republishes the total, retained, to `myhome/energy/solar/available` — a source-agnostic signal that Shelly device scripts (e.g. `pool-pump.js`) subscribe to directly and act on themselves. This is a pure additive publisher: it has no dependency on `pool.device_id` and is not gated behind any pool-related flag. It starts automatically whenever at least one solar source is configured (today: Beem credentials); there is no separate enable flag.

A source whose last reading is older than `solar.stale_after` is excluded from the sum but does not block other, fresher sources from being summed and republished.

| Key | Env var | Flag | Default | Description |
|-----|---------|------|---------|-------------|
| `solar.stale_after` | `MYHOME_SOLAR_STALE_AFTER` | `--solar-stale-after` | `5m` | Exclude a source's last reading from the total once it is older than this |

## SFR Box

Credentials for the SFR home gateway. Authentication is skipped when either value is empty.

| Key | Env var | Default | Description |
|-----|---------|---------|-------------|
| `sfr.username` | `MYHOME_SFR_USERNAME` | — | SFR box admin username |
| `sfr.password` | `MYHOME_SFR_PASSWORD` | — | SFR box admin password |

## Attendance

The attendance service (#916, epic #941) answers "is anybody home?". Its first source records the Wi-Fi stations of the house's access points in the events database, every `attendance.poll`:

- `wifi.connected`, `wifi.disconnected` and `wifi.roamed` for devices myhome knows by MAC address (Shelly devices and the like). A device is recorded `wifi.disconnected` only once it has been missing from every access point for `attendance.disconnect_after`; one that comes back sooner is not recorded at all (battery sensors leave the network for a few minutes between transmissions). A device last seen on an access point that is not answering is not counted as missing;
- `wifi.stations_changed` on device `house`, when the number of stations with a private (locally administered) address, as phones use, changes or when the set of access points not answering changes, and once after a start. Its data carries the total, private and known counts, in all and per access point;
- `wifi.ap_down` (after 4 failed polls in a row) and `wifi.ap_up`.

Addresses of devices myhome does not know are counted, never stored or logged. The service is enabled when `attendance.access_points` or `attendance.snmp_access_points` is not empty. The access points in `attendance.access_points` must speak OpenWrt ubus JSON-RPC (`http://<ap>/ubus`). Those in `attendance.snmp_access_points` are read over SNMP v2c (port 161, 3 s timeout, one retry): the client table is a vendor table, so its OID is configuration, never code. The agent gives no signal strength, so a phone seen by both kinds of access point counts once, on the ubus one. An SNMP access point with no client OID or no community is logged as an error and skipped.

| Key | Env var | Default | Description |
|-----|---------|---------|-------------|
| `attendance.access_points` | `MYHOME_ATTENDANCE_ACCESS_POINTS` | — | Addresses of the access points (list; space-separated in the environment) |
| `attendance.poll` | `MYHOME_ATTENDANCE_POLL` | `60s` | How often the station lists are read |
| `attendance.disconnect_after` | `MYHOME_ATTENDANCE_DISCONNECT_AFTER` | `15m` | How long a known device must be missing from every access point before `wifi.disconnected` is recorded |
| `attendance.ap_username` | `MYHOME_ATTENDANCE_AP_USERNAME` | `root` | ubus login of the access points |
| `attendance.ap_password` | `MYHOME_ATTENDANCE_AP_PASSWORD` | empty | ubus password; empty for access points with no device password. Keep it in `.env` |
| `attendance.snmp_access_points` | `MYHOME_ATTENDANCE_SNMP_ACCESS_POINTS` | — | Addresses of the access points read over SNMP (list; space-separated in the environment) |
| `attendance.snmp_clients_oid` | `MYHOME_ATTENDANCE_SNMP_CLIENTS_OID` | — | OID of the table column whose values are the clients' MAC addresses; required with `attendance.snmp_access_points` |
| `attendance.snmp_count_oid` | `MYHOME_ATTENDANCE_SNMP_COUNT_OID` | — | Optional OID of the scalar holding the number of clients. When set, a walk that disagrees with it is an error, so a mistyped client OID fails the access point (`wifi.ap_down`) instead of reading as an empty house |
| `snmp.get_community` | `MYHOME_SNMP_GET_COMMUNITY` | — | Read-only SNMP v2c community. Secret: `.env` only, never logged |

## Robot Vacuum

The iRobot Roomba integration (see [`docs/vacuum.md`](vacuum.md)) is enabled automatically when both `vacuum.blid` and `vacuum.password` are set and non-empty; there is no separate enable flag. Without them the daemon logs `Robot vacuum integration disabled`, opens no robot connection, and `vacuum.list` returns no robot.

The password is a secret: set it in `/var/lib/myhome/.env` (prompted by `sudo dpkg-reconfigure myhome`; see `example.env`), never as a flag and never in `myhome.yaml`. It is not stored in `myhome.db`. Get the id and password with `myhome ctl vacuum pair`, which prints the `MYHOME_VACUUM_*` lines to copy into `.env`.

| Key | Env var | Default | Description |
|-----|---------|---------|-------------|
| `vacuum.blid` | `MYHOME_VACUUM_BLID` | — | Robot id (BLID), printed by `myhome ctl vacuum pair` |
| `vacuum.password` | `MYHOME_VACUUM_PASSWORD` | — | Robot local password, printed by `myhome ctl vacuum pair` (`.env` only) |
| `vacuum.host` | `MYHOME_VACUUM_HOST` | — | Optional fixed robot IP, used instead of broadcast discovery (e.g. with a DHCP reservation, or where broadcast does not reach the robot). Empty: discovery by BLID, falling back to the last address the robot was reached at |
| `vacuum.bridge` | `MYHOME_VACUUM_BRIDGE` | `true` | Publish the robot's state to the MQTT broker and serve commands from it (#782). On by default since #917; it only acts when the robot is configured (`vacuum.blid` and `vacuum.password`), and its single-owner guard keeps a second daemon with the robot credentials from taking the robot's connection away from a running owner. Retained `vacuum/<id>/state`, `rooms` and `availability` (heartbeat every 30 s), and a `vacuum/<id>/cmd` subscription answered on `vacuum/<id>/result`; commands older than 30 s, duplicate ids and retained replays are refused. Single-owner guard: if another process's fresh availability (identified by hostname plus a random per-boot id, not the instance name) is already retained, the daemon logs an error and does not connect to the robot; it re-checks every 30 s and takes over once that heartbeat has been stale for 90 s (so a restart after a crash waits at most that long). Room cleans via `clean_regions` are refused for regions or maps the daemon does not know, or whose map changed. Commands queue at most two deep (a third gets a `busy` result). Known limit (#791): the guard runs only at start; once a daemon owns the robot it never re-checks for a rival, so after a broker gap of more than 90 s, or when two daemons start at the same time, both can connect. `false`: the broker is not touched, as before the bridge existed. The robot password is never published |
| `vacuum.wake` | `MYHOME_VACUUM_WAKE` | `false` | After each failed connect attempt, send a short ICMP echo burst (at most 3 packets, at most 2 s) to the robot, to wake a dozing Wi-Fi radio (#630). Needs root or CAP_NET_RAW (the packaged unit runs as root); otherwise it is logged once and skipped. Experimental: off until measured |

### iRobot cloud account (room names)

Optional, and independent of `vacuum.*` above (those stay the robot's own local credentials). When both `irobot.email` and `irobot.password` are set, the daemon logs in to the iRobot cloud **once at start** (in the background; it never delays or blocks startup) and on `myhome ctl vacuum rooms sync`, to fetch the robot's rooms: region ids, names and room types. There is no periodic sync. The cloud is then the source of truth for room names (see [`docs/vacuum.md`](vacuum.md#rooms)). Without them, the daemon logs `iRobot cloud room sync disabled` and rooms are learned from the robot only.

Room sync also needs the robot configured (`vacuum.blid` and `vacuum.password`): the daemon asks the cloud for that robot's maps only. Only plain email+password accounts work (not Google/Apple sign-in or two-factor). Each sync makes a single login attempt, with no retry. Both values are secrets and go in `/var/lib/myhome/.env` only (prompted by `sudo dpkg-reconfigure myhome`; see `example.env`). They are never flags or YAML values, and are never stored in `myhome.db`, logged or returned over RPC.

| Key | Env var | Default | Description |
|-----|---------|---------|-------------|
| `irobot.email` | `MYHOME_IROBOT_EMAIL` | — | iRobot app account email (`.env`) |
| `irobot.password` | `MYHOME_IROBOT_PASSWORD` | — | iRobot app account password (`.env` only) |

## Pool

`pool-pump.js` itself tracks how many seconds it has run today and how much water-volume turnover
it has achieved, mirroring both to KVS (`script/pool-pump/runtime-sec`, `script/pool-pump/turnover-today`)
as it starts/stops (see `docs/beem-energy.md` "Part 3"). The daemon's `PoolNotices` type
(`myhome/daemon/pool_notices.go`) just reads those KVS values back — no separate pool database, and
no dependency on the shared events database — to power `ctl pool status`, the web UI's pool tags,
and the `pool.turnover_today` notice recorded whenever the pump stops.

### Example

```yaml
pool:
  device_id: "aabbccddeeff"
  enabled: true
```

### Options

| Key | Env var | Flag | Default | Description |
|-----|---------|------|---------|-------------|
| `pool.device_id` | `MYHOME_POOL_DEVICE_ID` | `--pool-device-id` | — | Pool Shelly device ID (e.g. `shellyplus1pm-aabbccddeeff`) |
| `pool.enabled` | `MYHOME_POOL_ENABLED` | `--enable-pool` | `false` | Enable pool runtime tracking |

### Editing `pool-pump.js` configuration by hand (packed value)

`pool-pump.js` reads its runtime configuration from **one** KVS value, `script/pool-pump/config`: a
comma-separated list whose first element is the pack version (`1`), followed by the runtime fields in
the order of `internal/shelly/scripts/pool-pump.schema.json` (everything except `speed`, which stays
its own key, and the CLI-only keys). `ctl pool add`/`setup` writes it, after the per-key values. A
device that only has the per-key values (an upgrade) is migrated by the script itself: on its first
start it reads the per-key values and writes the packed value, but only if every read returned a
value.

**Once the packed value exists it wins**: editing a per-key value by hand
(`ctl shelly kvs set <device> script/pool-pump/<key> ...`, other than `speed`) has no effect. To apply
a hand edit, delete the packed value and restart the script, which rebuilds it from the per-key values:

```bash
go run ./myhome ctl shelly kvs delete <device>.local script/pool-pump/config
go run ./myhome ctl shelly script stop <device>.local pool-pump.js
go run ./myhome ctl shelly script start <device>.local pool-pump.js
```

The packed value is at most 253 characters (the Shelly KVS value limit in the Shelly docs; not checked
on a device); the CLI refuses to write a longer one.

### Solar-driven pool pump

Solar-driven pump control no longer lives in the daemon. As of the #401 redesign, `pool-pump.js`
itself subscribes to the daemon-published `myhome/energy/solar/available` topic (see
`docs/beem-energy.md` "Part 2") and decides for itself whether to start/stop, using its own
KVS-configured hysteresis thresholds (`script/pool-pump/solar-*` keys — see `docs/pool-pump.md`)
and its own existing `doStart`/`doStop`. This keeps the anti-cycling fuse, `isMyTurnToRun()`, and
water-supply protection in force for solar-triggered runs exactly as for scheduled/manual runs, and
lets the pump keep working on its forecast-derived schedule when the daemon is down.

The daemon's only remaining role here is publishing the aggregate solar wattage (see "Solar
Aggregator" above) and reading back the on-device runtime/turnover accumulators described above for
`ctl pool status` and the `pool.turnover_today` notice.

## Notice & Email (SMTP)

The notice service (see `docs/notice-events-plan.md`) curates a `notice` severity for events worth a human's attention — the daily pool/garden plans, solar pump on/off, and motion at night or while the home is unoccupied — and emails a daily digest. Unlike the events/occupancy/temperature services, it is **not** auto-enabled with the device manager: it depends on both the events and occupancy services already running, so an operator opts in explicitly with `notice.enabled: true` or `--enable-notice-service`.

Email sending uses the agnostic `myhome/notify.Mailer` interface; the only implementation today targets Gmail via an [App Password](https://myaccount.google.com/apppasswords) over STARTTLS/587 (works with any standards-compliant SMTP server, not just Gmail). **Email is silently skipped — not an error — whenever `smtp.from` is empty.** This lets the notice service run unconditionally (motion notices are still recorded as events even with email off); only the digest send is disabled. Credentials are written to `/var/lib/myhome/.env` by `dpkg-reconfigure myhome` (see the package's `postinst.sh`), never to the YAML config file.

### Example

```yaml
notice:
  enabled: true
  night_start: "22:00"
  night_end: "06:00"
  digest_hour: 8

smtp:
  host: "smtp.gmail.com"
  port: 587
  # username/password/from/to are credentials — set via .env / MYHOME_SMTP_*,
  # never in this file.
```

### Options

| Key | Env var | Flag | Default | Description |
|-----|---------|------|---------|-------------|
| `notice.enabled` | `MYHOME_NOTICE_ENABLED` | `--enable-notice-service` | `false` | Enable the notice service (motion rule + daily email digest) |
| `notice.night_start` | `MYHOME_NOTICE_NIGHT_START` | `--notice-night-start` | `22:00` | Night window start (`HH:MM`, 24h), used by the motion notice rule |
| `notice.night_end` | `MYHOME_NOTICE_NIGHT_END` | `--notice-night-end` | `06:00` | Night window end (`HH:MM`, 24h); the window may wrap past midnight |
| `notice.digest_hour` | `MYHOME_NOTICE_DIGEST_HOUR` | `--notice-digest-hour` | `8` | Local hour (0-23) at which the daily digest email is sent |
| `smtp.host` | `MYHOME_SMTP_HOST` | `--smtp-host` | `smtp.gmail.com` | SMTP host |
| `smtp.port` | `MYHOME_SMTP_PORT` | `--smtp-port` | `587` | SMTP port (STARTTLS submission) |
| `smtp.username` | `MYHOME_SMTP_USERNAME` | — | — | SMTP auth username (credential; `.env` only) |
| `smtp.password` | `MYHOME_SMTP_PASSWORD` | — | — | SMTP auth password — for Gmail, an App Password (credential; `.env` only) |
| `smtp.from` | `MYHOME_SMTP_FROM` | — | — | Envelope/header From address. **Empty disables email sending entirely.** |
| `smtp.to` | `MYHOME_SMTP_TO` | — | — | Recipient address, or comma-separated list of addresses (credential; `.env` only) |
