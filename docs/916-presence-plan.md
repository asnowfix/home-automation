# Presence from the access points' station lists (#916)

> Last updated: 2026-12-10. Design written; no phase started.

## Goal

The vacuum agenda (#839, #919) needs to know when the house is empty. It needs to know whether
anybody is home, not who. The signal must be passive (nothing installed on the phones, no active
probing) and must not undo the phones' private Wi-Fi addresses. This plan replaces the phone part of
today's away signal (`myhome/occupancy/away.go`, from #917) with the only phone source that stayed
correct through a measured empty day, and adds the human activity sources that measured as reliable.

The occupancy window (`myhome/occupancy`, 12 h) and its consumers (the notice service, heater
scripts) are out of scope and keep their behaviour.

## Current state

- `away.go` (#917): away turns true after `away_after` (15 min) with no Gen2 `input:` change and no
  phone "seen". A phone is "seen" when an entry of the box's `lan.getHostsList` has a name containing
  `iPhone` and `status=online`, polled every 5 min.
- Measured on the NAS on 2026-12-09, a day when the house was empty for about 11.5 h: the box listed
  the same 4 phone entries as `online` all day, so the away signal never turned true. The box's
  `online` status is not a presence signal. It probably follows the 24 h DHCP lease; the box's REST
  API has no setter for the lease.
- The box's own radios are switched off: every Wi-Fi device in the house is associated to one of
  several separate access points. The box's `wlan*.getClientList` calls answer with 0 stations.
- Since commit `5045ab57`, switch on/off events in `events.db` carry the device's `source`.

## What was measured (2026-12-08 to 2026-12-10, read-only, counts only)

A logger on the NAS read the station list of the three indoor access points every 60 s for 26 h,
counting stations and, among them, stations with a private (locally administered) MAC address.

| Source | Result | Verdict |
|---|---|---|
| Indoor access points: private-address stations, summed over the APs | 3-4 while people were home, including the whole night. Fell to 0 within about 4 min of the last departure, stayed at 0 for the whole empty period (not one non-zero minute), and rose again within about 4 min of the return. | **Primary signal** |
| Same, poll failures | 2 failed polls in 1,570, each on one AP and isolated (the next poll succeeded) | needs keep-last |
| Box `lan.getHostsList` | phones `online` all day while away | ruled out |
| Today's away signal | never true during the empty period | replaced |
| Entrance gate commands | one before each departure and each return; the gate is used on 73 of the last 90 days | **activity** |
| Inner door sensors (BLU) | correct but sparse: first evening state change about 2 h after the return. They also re-report their state periodically, so only a state change counts. | **activity** |
| Switch `source` | `button` (wall button) is a person. `loopback` (device scripts: heater schedules, motion-driven lights), `SHC` (cloud: app taps *and* cloud schedules, including radiator commands while the house was empty) and `timer` are mixed or automatic. | **`button` only** |
| Outdoor BLU motion sensors | outdoor (animals, passers-by), and they emit "cleared" without a prior "detected" | excluded |

Phones asleep overnight stayed associated, so the count does not drop at night. No device with a
private address stays at home all day (the count was exactly 0 for 11.5 h), so nothing pins the
house as occupied.

## Design

### Signals

1. **Stations**: the number of stations with a private MAC address, summed over the configured
   access points, polled every `presence_poll` (60 s). The addresses are read, tested for the
   locally-administered bit (first octet `& 0x02`) and discarded. Only the count is kept.
2. **Human activity**: any of
   - a Gen2 `input:` change (as today);
   - a switch output change whose `source` is `button`;
   - a state change (not a re-report) of a configured BLU door/window sensor (inner doors);
   - a BLU button press;
   - any switch command on a configured gate device.

### Away rule

Away turns true only when all of these hold:

1. the station count has been 0 for `phone_absent_after` (10 min);
2. no human activity for `away_after` (15 min, the existing key);
3. the sampler is healthy (see below);
4. at least `phone_absent_after` has passed since the service started (a restart cannot produce away).

Away turns false immediately on a non-zero station count or on any human activity. Arrival through
the gate therefore ends away within seconds, before the phones rejoin the Wi-Fi.

With the measured lags, leaving is detected about 15 min after the last person leaves (the 10 min
hold starts about 4 min after departure; the 15 min activity quiet started at the gate).

### Sampler health

Each access point keeps its last count for up to 3 failed polls (measured: failures are isolated).
After that the sampler is unhealthy: away cannot turn true and an `occupancy.presence_unavailable`
warning is recorded. `occupancy.presence_restored` is recorded when every AP answers again. With no
access point configured, the away signal is disabled and a warning is logged at start (this replaces
the owner rule "no known phone means never away").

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
  was considered and not used for that reason, and to keep a vendor name out of `go.mod`.
- Failed logins are limited by the APs (a failed login reports the attempts left). The client stops
  after one failed login per AP and reports it until the configuration changes; it never retries a
  login in a loop.

The interfaces are listed once per session and cached. Polling then costs one `iwinfo.assoclist` per
Wi-Fi interface per AP.

### Code layout

| File | Change |
|---|---|
| `pkg/ubus/` (new module, `go work use`) | client above, with `httptest` tests |
| `myhome/occupancy/presence.go` (new) | `Sampler` interface (`Sample(ctx) (Sample, error)`), ubus implementation, keep-last per AP |
| `myhome/occupancy/away.go` | the away rule above, driven by samples and activity instead of a single timer reset |
| `myhome/occupancy/occupancy.go` | new activity inputs (switch `source`, BLU doors and buttons, gate); the hosts-list poll keeps feeding only the 12 h occupancy |
| `myhome/daemon/daemon.go` | wiring and configuration |

### Configuration (the four-file rule)

| Key | Env | Default |
|---|---|---|
| `daemon.occupancy_access_points` | `MYHOME_DAEMON_OCCUPANCY_ACCESS_POINTS` | empty (away disabled) |
| `daemon.occupancy_presence_poll` | `MYHOME_DAEMON_OCCUPANCY_PRESENCE_POLL` | `60s` |
| `daemon.occupancy_phone_absent_after` | `MYHOME_DAEMON_OCCUPANCY_PHONE_ABSENT_AFTER` | `10m` |
| `daemon.occupancy_activity_devices` | `MYHOME_DAEMON_OCCUPANCY_ACTIVITY_DEVICES` | empty: inner-door sensors and gate devices, by device id |
| `daemon.occupancy_away_after` (exists) | `MYHOME_DAEMON_OCCUPANCY_AWAY_AFTER` | `15m` |

The access point login comes from `/var/lib/myhome/.env` only: `MYHOME_OCCUPANCY_AP_USERNAME` and
`MYHOME_OCCUPANCY_AP_PASSWORD`. The device lists live in the NAS configuration, never in the
repository.

### Events (`events.db`, device `house`, component `occupancy`, counts only)

- `occupancy.stations_changed` (info): `{stations, healthy}` on each change of the count.
- `occupancy.away_changed` (exists): adds `cause` (`stations`, `button`, `door`, `gate`, `input`,
  `timeout`) and, on a return, `away_for`.
- `occupancy.presence_unavailable` (warn) and `occupancy.presence_restored` (info).

No MAC address, host name or IP of a phone is published, logged or stored.

## Known gaps and risks

- **The outdoor access point is not read.** It uses a different local API. A person outside whose
  phone roams to it is not counted: away can turn true while somebody is in the garden. Gate commands
  and the 15 min activity quiet reduce this but do not cover it. The cost is a clean starting while
  somebody is outside, and the robot docks on the next activity. The `Sampler` interface lets a
  second source be added later.
- **Departures on foot** do not use the gate. Away then relies on the station count alone, which
  measured cleanly.
- **Visitors' phones count as presence.** That is correct for "is anybody home".
- **A new device with a private address left at home** (a tablet, a second phone) would block away.
  That is the safe direction; `occupancy.stations_changed` shows it.

## Phases

1. `pkg/ubus` client and tests (fake server: login, re-login on denied session, one failed login
   stops, timeout, no secret in logs). Done when `make test` passes.
2. `presence.go` sampler with keep-last and health, fake-AP tests. Done when tests cover: isolated
   failures keep the count, 4 failures make it unhealthy, private-bit classification.
3. Away rule in `away.go`. Done when tests cover: no away before `phone_absent_after` after start;
   no away while unhealthy; a gap shorter than `phone_absent_after` gives no away; each activity
   source ends away; a re-reported door state does not count.
4. Activity inputs, configuration (four files), daemon wiring, events. Done when `make test` passes
   and the daemon starts with and without access points configured.
5. On the NAS: install a build, configure the access points and activity devices, and compare 2
   weeks of `occupancy.away_changed` against the household's known absences before #919 acts on the
   signal. Done when the back edges with `away_for < 30m` and cause other than `gate` are counted
   (target: none).

## Dependencies

Stacked on #927 (branch `feat/917-vacuum-presence-events`), which holds `away.go` and the switch
`source` field. Blocks #919.
