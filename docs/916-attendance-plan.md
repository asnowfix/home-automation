# Attendance service (#916, epic #941)

This plan covers the core service (#941 steps 0 to 5). The consumers (vacuum start and dock, notice
service, heaters, presence calendar and day types) are planned in the epic #941.

> Last updated: 2026-12-11. Phase 1 done; phase 2 code done, NAS pending; phase 4 done.

## Goal

A reliable attendance service: one answer to "is anybody home?", which every part of the house can
rely on. It says whether anybody is home, not who. It is passive (nothing installed on the phones, no
active probing) and does not undo the phones' private Wi-Fi addresses.

Three consumers read presence today, each from a different and unreliable signal:

| Consumer | Reads | Signal today |
|---|---|---|
| Heaters (`heater.js`, `heater-data-relay.js`, `heater-controller.js` gate 3) | `myhome/occupancy` | occupied for 12 h after any input change or a box host named `iPhone` seen `online` |
| Notice service (motion while away) | `occupancy.Service.IsOccupied` | same |
| Vacuum agenda (#919, dry run in #917) | `myhome/occupancy/away` | 15 min with no input change and no such host seen |

The attendance service replaces these signals with one that was measured against the household's
real absences. It reports its own health and the measured error rates, so each consumer can be moved
to it on evidence.

## What "reliable" means here

Each property has a test (unit) or a measurement (NAS) that confirms it.

1. **Correct.** A false absence (somebody is home, the service says absent) is the costly error: the
   robot starts on somebody, the heaters cool an occupied house. Target: none in a 2-week shadow
   run. A false presence only delays the robot or keeps a room warm.
2. **Fast.** Arrival is detected within seconds when it comes through the gate, within about 5 min
   otherwise. Departure is detected within about 20 min.
3. **Honest about what it does not know.** Three states, not two: `present`, `absent`, `unknown`.
   `unknown` covers a source down, the minutes after a daemon start, and missing configuration. It is
   never turned into `absent`. Each consumer decides what `unknown` means for it (the vacuum: do not
   start; the heaters: keep the last state).
4. **Restart-safe.** A daemon restart (every 2 days by design) starts in `unknown` and cannot produce
   `absent` until a full hold time of fresh samples has passed.
5. **Measurable after the fact.** Every state change and every source outage is recorded in
   `events.db` with its cause and duration, so the error rates are queries, not guesses.
6. **Private.** Only counts leave memory. No MAC address, host name or IP of a phone is published,
   logged or stored.
7. **Local.** Every source is on the LAN; internet loss changes nothing. Shelly devices keep working
   without the daemon (no device script depends on attendance for its core function).

## What was measured (2026-12-08 to 2026-12-10, read-only, counts only)

A logger on the NAS read the station list of the three indoor access points every 60 s for 26 h,
counting stations and, among them, stations with a private (locally administered) MAC address. On
2026-12-09 the house was empty for about 11.5 h; the owner confirmed the return time.

| Source | Result | Verdict |
|---|---|---|
| Indoor access points: private-address stations, summed over the APs | 3-4 while people were home, including the whole night. Fell to 0 within about 4 min of the last departure, stayed at 0 for the whole empty period (not one non-zero minute), and rose again within about 4 min of the return. | **primary source** |
| Same, poll failures | 2 failed polls in 1,570, each on one AP and isolated (the next poll succeeded) | needs keep-last |
| Box `lan.getHostsList` | phones `online` all day while away | ruled out |
| Today's away signal | never true during the empty period | replaced |
| Today's occupancy | `occupied` all day while away | replaced |
| Entrance gate commands | one before each departure and each return; the gate is used on 73 of the last 90 days | **activity** |
| Inner door sensors (BLU) | correct but sparse: first evening state change about 2 h after the return. They also re-report their state periodically, so only a state change counts. | **activity** |
| Switch `source` | `button` (wall button) is a person. `loopback` (device scripts: heater schedules, motion-driven lights), `SHC` (cloud: app taps *and* cloud schedules, including radiator commands while the house was empty) and `timer` are mixed or automatic. | **`button` only** |
| Outdoor BLU motion sensors | outdoor (animals, passers-by), and they emit "cleared" without a prior "detected" | excluded |

Phones asleep overnight stayed associated, so the count does not drop at night. No device with a
private address stays at home all day (the count was exactly 0 for 11.5 h), so nothing pins the
house as present.

## Design

### Sources

1. **Stations**: the number of distinct stations with a private MAC address over all configured
   access points, indoor and outdoor, polled every `poll` (60 s). The access points are one pool: a
   phone indoors may stay on the outdoor AP and a phone outside may stay on an indoor one (owner,
   2026-12-11), so no AP means "inside" or "outside". Within one poll the addresses are
   deduplicated (a phone roaming between two APs during the poll counts once), tested for the
   locally-administered bit (first octet `& 0x02`) and discarded. Only the count is kept.
2. **Human activity**: any of
   - a Gen2 `input:` change;
   - a switch output change whose `source` is `button`;
   - a state change (not a re-report) of a configured BLU door/window sensor (inner doors);
   - a BLU button press;
   - any switch command on a configured gate device.

### State machine

The decision is a pure function, `decide(prev State, in Inputs, now time.Time) State`, with no I/O,
so every rule is a table-driven test. A runner feeds it samples, activity and a 10 s tick.

- `unknown` → `present`: a non-zero station count or any activity.
- `unknown` → `absent`: never directly. The service must first be healthy and see 0 stations and no
  activity for the full hold times below.
- `present` → `absent`, only when all hold:
  1. the station count has been 0 for `stations_absent_after` (10 min);
  2. no human activity for `quiet_after` (15 min);
  3. every access point answered (see health);
  4. at least `stations_absent_after` since the service started.
- `absent` → `present`: at once on a non-zero station count or any activity. Arrival through the
  gate therefore ends `absent` within seconds, before the phones rejoin the Wi-Fi.
- any → `unknown`: health lost. `unknown` → `present` or `absent` again once healthy, under the
  same rules (the hold times count only healthy time).

With the measured lags, departure is detected about 15 min after the last person leaves (the 10 min
hold starts about 4 min after departure; the 15 min quiet started at the gate).

### Health

Each access point keeps its last count for up to 3 failed polls (measured: failures are isolated).
After that the service is unhealthy and goes `unknown`, and `attendance.source_down` (warn) is
recorded; `attendance.source_up` (info) when every AP answers again. With no access point configured,
the service stays `unknown` and logs a warning at start.

### Interface

- Retained MQTT topic `myhome/attendance`:
  `{"state":"present|absent|unknown","since":<unix>,"cause":"stations|gate|door|button|input|quiet|source_down|start"}`.
- RPC `attendance.get` (the four-step RPC rule): the same object, plus `stations` (the count) and
  `sources` (per-AP up/down, by configured address).
- Go: `(*attendance.Service).State()` for in-process consumers (notice service, vacuum).
- Events (`events.db`, device `house`, component `attendance`): `attendance.changed` (info, `{state,
  prev, cause, prev_for}`), `attendance.stations_changed` (info, `{stations}`), `attendance.source_down`
  and `attendance.source_up`.

### Access point client: `pkg/ubus`

The indoor access points answer the OpenWrt ubus JSON-RPC protocol on `http://<ap>/ubus`:

- `session.login` (`username`, `password`) returns a session id; `session.destroy` ends it;
- `iwinfo.devices` lists the Wi-Fi interfaces; `iwinfo.assoclist {device}` lists the stations
  associated to one interface (`mac`, `signal`, `noise`, `rx`, `tx`, `inactive`; `inactive` is always
  0 on these APs, so only the association is usable).

`pkg/ubus` is a small generic client (no MyHome logic, per the three-tier rule):

- `Login`, `Call`, and typed `Devices` and `AssocList`;
- the session is kept and reused; on an access-denied or expired-session answer it logs in again
  once and retries once;
- every HTTP call has a timeout (5 s); errors name the AP address and the method only;
- the password and the session id are never logged, even at debug. An existing third-party client
  was considered and not used for that reason, and to keep a vendor name out of `go.mod`;
- the APs limit failed logins (a failed login reports the attempts left). The client stops after one
  failed login per AP and reports it until the configuration changes; it never retries a login in a
  loop.

The interfaces are listed once per session and cached. Polling then costs one `iwinfo.assoclist` per
Wi-Fi interface per AP.

### Code layout

| Path | Content |
|---|---|
| `pkg/ubus/` (new module, `go work use`) | the client above, with `httptest` tests |
| `myhome/attendance/` (new module) | `decide.go` (pure state machine), `stations.go` (`StationSource` interface, ubus implementation, keep-last, health), `activity.go` (MQTT listeners for the activity sources), `service.go` (runner, publish, events), `rpc.go` |
| `internal/myhome/attendance.go`, `const.go`, `methods.go` | RPC types and verb |
| `myhome/daemon/daemon.go` | wiring; the event recorder is injected as in `occupancy` |

`myhome/occupancy` is not grown further. It is retired consumer by consumer (phase 6).

### Configuration (the four-file rule)

| Key | Env | Default |
|---|---|---|
| `attendance.enabled` | `MYHOME_ATTENDANCE_ENABLED` | `false` until phase 5 |
| `attendance.access_points` | `MYHOME_ATTENDANCE_ACCESS_POINTS` | empty (`unknown`) |
| `attendance.poll` | `MYHOME_ATTENDANCE_POLL` | `60s` |
| `attendance.stations_absent_after` | `MYHOME_ATTENDANCE_STATIONS_ABSENT_AFTER` | `10m` |
| `attendance.quiet_after` | `MYHOME_ATTENDANCE_QUIET_AFTER` | `15m` |
| `attendance.activity_devices` | `MYHOME_ATTENDANCE_ACTIVITY_DEVICES` | empty: inner-door sensors and gate devices, by device id |

The indoor access points refuse the station list to an anonymous ubus session, so the client
always calls `session.login`. Their login is optional configuration: `MYHOME_ATTENDANCE_AP_USERNAME`
and `MYHOME_ATTENDANCE_AP_PASSWORD` in `/var/lib/myhome/.env`, needed only once a device password is
set on them (none is set today, so the default login is used). The outdoor access point is read over
SNMP v2c (#943): `attendance.snmp_access_points`, the vendor OIDs `attendance.snmp_clients_oid` and
`attendance.snmp_count_oid`, and the read community `MYHOME_SNMP_GET_COMMUNITY` in `.env`. The device
lists and OIDs live in the NAS configuration, never in the repository.

## Known gaps and risks

- **The outdoor access point** (owner, 2026-12-10: in scope) does not speak ubus. It is read over
  SNMP v2c by a second `StationSource`, `SNMPSource` (#943): one row per client, value the client's
  MAC, no signal strength (signal 0 = unknown, which loses to any measured signal in the merge).
  Until it is configured on the NAS, a phone associated to it is not counted.
- **Departures on foot** do not use the gate. `absent` then relies on the station count alone, which
  measured cleanly.
- **Visitors' phones count as presence.** That is correct for "is anybody home".
- **A new device with a private address left at home** (a tablet, a spare phone) holds `present`.
  That is the safe direction; `attendance.stations_changed` shows it.
- **One measured empty day** is the evidence so far. The shadow run (phase 5) is what turns it into
  an error rate.

## Phases

Owner, 2026-12-11: event collection comes first, starting with the devices' Wi-Fi online status read
from the access points (the indoor ones first).

1. `pkg/ubus` client and tests (fake server: login, session reuse, re-login on a refused session,
   one refused login stops, timeout, no secret in errors). ✅ DONE
2. **Wi-Fi station collector** (`myhome/attendance/wifi.go`, `ubus.go`), wired into the daemon,
   configured by `attendance.access_points`, off when empty. It records:
   - `wifi.connected` / `wifi.disconnected` (after the device has been missing for `attendance.disconnect_after`, default 15 min, #958) / `wifi.roamed` for devices
     myhome knows by MAC, silent at the first poll after a start;
   - `wifi.stations_changed` on device `house`, only when the private count or the set of access
     points not answering changes (and at the baseline); total, private and known counts, in all
     and per access point, ride in its data (#958);
   - `wifi.ap_down` after 4 failed polls in a row (keep-last for 3), `wifi.ap_up`.

   Unknown addresses are counted, never stored. Done when `make test` passes; then on the NAS:
   configured with the indoor access points, events checked in `events.db`. Code ✅ DONE, NAS pending.
3. Other collection gaps for attendance: check that Gen2 `input:` changes, BLU door state changes and
   BLU buttons are all in `events.db` (switch `source` is since `5045ab57`); outdoor access point
   source (SNMP, #943).
4. `decide.go` and its table tests: no `absent` before the hold after start; no `absent` while
   unhealthy; a gap shorter than the hold gives no `absent`; each activity source ends `absent`; a
   re-reported door state does not count; `unknown` never becomes `absent` directly.
   ✅ DONE: `myhome/attendance/decide.go` (`Machine`: `NewMachine`, `Sample`, `Activity`, `Tick`,
   `Status`; `ActivityFilter.Classify` for the activity sources), tests in `decide_test.go`. Choices
   made where the rules above leave room, each covered by a test:
   - losing health resets the station hold (stations not seen are not "0 stations") and pauses the
     quiet hold, so after any outage `absent` needs a fresh `stations_absent_after` of healthy samples;
   - positive evidence wins over health: a non-zero count from the sources still up, or activity,
     gives `present` while a source is down; `present` then holds for `quiet_after` after the last
     activity before it falls to `unknown`;
   - the first state of a door sensor or input seen after a start is a baseline, not a change;
   - any switch change on a configured activity device is a gate command, whatever its `source`.

   Restart survival (owner, 2026-12-12) ✅ DONE in the same file: `(*Machine).Snapshot()` /
   `RestoreMachine(cfg, snap, now, maxAge)` and `(*ActivityFilter).Snapshot(now)` /
   `RestoreActivityFilter(devices, snap, now, maxAge)`, with JSON types `MachineSnapshot` and
   `FilterSnapshot`. A snapshot older than `maxAge`, or taken after `now`, is refused, and the
   machine starts fresh (`unknown`, cause `start`). A restored machine resumes with its original
   `since`, cause and hold progress. The time between the snapshot and the restart adds nothing to
   the holds. Until its first sample, a restored state is kept for at most `maxAge` after the
   snapshot was taken; past that, or on an unhealthy first sample, it falls to `unknown`. Stations
   or activity still give `present` at once. Restored door and input baselines make the first
   change after a restart count. Part B (phase 5) saves both snapshots as one overwritten row in
   `myhome.db` on every state change, at SIGTERM and every `attendance.save_period`. It restores
   them at start when they are younger than `attendance.restore_max_age` (default 5m), and records
   `attendance.changed` with cause `restored` (`CauseRestored`, plus the snapshot's age) or `start`.
5. Service: topic, RPC, events, configuration, off by default, fed by the collector and the
   activity listeners. Done when `make test` passes and the daemon starts with and without access
   points configured.
6. **Shadow run on the NAS, 2 weeks**: enabled, published and recorded, read by nobody. The owner
   notes real absences; compare with `attendance.changed`. Done when the false-absence count is
   known (target: none) and the departure and arrival latencies are measured.
7. **Move the consumers**, one PR each, each on the shadow-run evidence and the owner's go-ahead,
   as planned in #941: the vacuum agenda (#919) reads `absent` instead of `myhome/occupancy/away`;
   the notice service reads `State()` for intruder detection. Heating does not follow live presence:
   it moves to a day plan (days, from calendars and weekday defaults) and uses live presence only
   for long absences (#941 steps 8 to 11).

## Dependencies

Stacked on #927 (branch `feat/917-vacuum-presence-events`), which holds the switch `source` field and
the away signal the vacuum reads today. Blocks #919 (the scheduler reads `absent` once phase 6 moves
it).
