# Wi-Fi selection during device setup (#978)

> Status: design, not implemented. Last updated 2026-12-27 after the owner's review of PR #979.
> Parent epic: #694. Related: #252 (names instead of IPs), #336 (devices behind a Shelly AP),
> #707 (connected-AP metric),
> #964 and #974 (channel choice and reboot during setup).

This repository is public. This document names no network, BSSID, MAC address, access-point make
or model, or password. "Indoor AP" and "outdoor AP" are the main access points; "Shelly AP" is a
Shelly device with its access point and range extender enabled.

## 1. Goal and scope

`ctl shelly setup` chooses and writes a device's Wi-Fi configuration:

1. Scan from the device.
2. Pick the best reachable main AP as `sta` and the next best as `sta1`.
3. Set `roam.rssi_thr` from the scan.
4. If no main AP is good enough, use a Shelly AP that has internet access.

The same logic serves a command that checks installed devices and proposes changes.

In scope: mains-powered Gen2 and later devices. Out of scope: Gen1, battery devices, and the
access points themselves (#694 phase 4).

The owner's decisions of 2026-12-19, listed in #978, are inputs here and are not reopened.
Section 10 lists the places where the code or the firmware documentation forces a detail the
decisions did not cover. Section 12 records the decisions of the PR review.

### Summary

- The daemon scans through the device, plans, and writes. `ctl` sends labels, never passwords.
- A Wi-Fi password is written only over HTTP, to a device that is on a main AP and that the daemon
  can dial directly.
- A device behind a Shelly AP is NAT'd. The code has no way to reach it over HTTP today: no mapped
  port, no trampoline. Such a device gets no password. It is assigned to its Shelly AP while it is
  still on a main AP, and afterwards the daemon sends it only commands that carry no secret, over
  MQTT.
- The database stores device names, never IP addresses. Addresses live in a memory cache. This is
  phase 0, because the other phases depend on it.
- Nothing relies on firmware behaviour that is neither documented nor measured. Section 9 lists the
  experiments, which run on spare devices only.

## 2. Evidence grades

Every firmware statement below carries one of these tags:

- **[DOC]**: quoted from the official Shelly documentation, URL given.
- **[KB]**: Shelly support article, not the API reference.
- **[FIELD]**: community report, single source.
- **[REPO]**: measured in this repository (issue, study or events database).
- **[DESK]**: read from this repository's code, not run.
- **[UNVERIFIED]**: not documented and not measured. Each has an experiment in section 9.

Sources:

- WiFi component: <https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/WiFi/> (read 2026-12-19)
- HTTP component: <https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/HTTP> (read 2026-12-27)
- Gen2 changelog: <https://shelly-api-docs.shelly.cloud/gen2/changelog/> (read 2026-12-19; the
  last ~64k characters, older entries, were not read)
- Range extender (KB): <https://allterco.freshdesk.com/en/support/solutions/articles/103000222505-range-extender-functionality>
- Wi-Fi signals (KB): <https://allterco.freshdesk.com/en/support/solutions/articles/103000221396-shelly-devices-and-wi-fi-signals>
- Earlier research in this repository: `docs/observability/research-community.md` (Wi-Fi sections)
  and `docs/observability/observability-study.md` section 3.

## 3. What the firmware does

| Behaviour | Grade | Finding |
|---|---|---|
| `sta1` | DOC | "Identical to `sta`. It will be used as fallback when the device is unable to connect to the `sta` network." Nothing on returning to `sta`, or on a retry schedule. |
| `roam.rssi_thr` | DOC | "Rssi threshold - when reached will trigger the access point roaming. Default value: -80". |
| `roam.interval` | DOC | "Interval at which to scan for better access points. Enabled if set to positive number, disabled if set to 0." Default 60. |
| Roaming between `sta` and `sta1` (two network names) | UNVERIFIED | The docs speak of "better access points" only. Whether roaming crosses network names, or only moves between BSSIDs of one name, is not stated. Experiment E1. |
| Return from `sta1` to `sta` | REPO, once | After the 2026-10-31 outage, two devices spent ~8 h on their fallback below -90 dBm, then moved to their primary without a reboot (`observability-study.md` §3). Mechanism unknown. Experiment E1. |
| Writing `sta`/`sta1` | DOC | "causes the Shelly to perform reconnection to the AP(s) about a second after the new config is stored". Clients over Wi-Fi "might experience disconnect events". |
| Passwords | DOC | `pass` is write-only and not returned by `WiFi.GetConfig`. `sta.pass` "Must be provided if you provide `ssid`". |
| `WiFi.SetConfig` result | DOC | Returns `restart_required`; the examples show `false`. Whether a Wi-Fi change ever needs a restart is not stated. |
| `WiFi.Scan` | DOC | No parameters. Results: `ssid` (`null` if hidden), `bssid`, `auth`, `channel`, `rssi`. No mention of duration or disturbance. |
| Scan filtering | DOC (changelog 1.5.0) | "`Wifi.Scan`: Return up to 20 results; Filter out APs with RSSI <= 85; Filter out hidden network APs". The sign is missing in the text; read as -85 dBm. So a weak AP, or a hidden network, never appears in a scan. |
| Scan cost (time, memory, link disturbance) | UNVERIFIED | Experiment E3. |
| `WiFi.GetStatus` | DOC | `sta_ip`, `status` (`disconnected`, `connecting`, `connected`, `got ip`), `ssid`, `bssid` (since 1.7.0), `rssi`, `channel` (since 2.0.0), `ap_client_count` (only with AP and range extender enabled). |
| Wi-Fi events | DOC | `sta_connecting`, `sta_connected`, `sta_ip_acquired`, `sta_connect_fail`, `sta_disconnected`. Whether they reach MQTT is not established (`research-community.md`, open question 7). |
| Range extender | DOC | Only on non-battery devices. Gives Shelly clients internet access through NAT. "advisable to enable range extender functionality only when the AP is secured." |
| Reaching a client through NAT | DOC + FIELD | `WiFi.ListAPClients` returns per client `mac`, `ip`, `ip_static`, `mport`, `since`. `mport` is "the port used by NAT. It maps to port 80 of the client." Two community reports reach a client at `<parent ip>:<mport>` ([1](https://community.home-assistant.io/t/shelly-device-connection-via-shelly-ap/803317), [2](https://community.home-assistant.io/t/shelly-gen2-range-extender-support/519860)). Not tried here, so unverified for this design: experiment E4. |
| Trampoline through the parent | DOC in part | `HTTP.GET`, `HTTP.POST` and `HTTP.Request` make a device send an HTTP request. "The total request length, including the URL with any GET arguments, headers and body, is limited to 8192 bytes." The docs do not say whether a parent can call a client of its own AP. Unverified: experiment E4. |
| Changing `enable` without sending `ssid` and `pass` | UNVERIFIED | `pass` is required "if you provide `ssid`". That a config with only `enable` is accepted, and keeps the stored password, is an inference. Experiment E7. |
| Client subnet | FIELD | Clients sit on `192.168.33.x` ([3](https://community.home-assistant.io/t/shelly-range-extender-does-it-work-for-other-devices/783328)); the docs only use `192.168.33.1` in examples. |
| Clients per Shelly AP | KB | "up to 5 devices per each device (GEN1 + GEN2)". Not in the API reference. Not measured. |
| Chained extenders | DOC (changelog 2.0.0) | "Range Extender: Fix chained setups" and "Fix unavailable AP on devices connected via Range Extender". Chains exist; the one-hop decision is stricter than the firmware. Firmware older than 2.0.0 had range-extender bugs: require 2.0.0 or later on both ends. |
| AP name may change | DOC (changelog 2.2.1) | Firmware 2.2.0 changed the device id, and with it the AP network name, on two device families; 2.2.1 reverted it. A stored AP name can go stale after a firmware update. |
| Factory AP after the station connects | UNVERIFIED | Whether a factory AP stays up, or comes back when the station link is lost. Experiment E6. |

Shelly's KB calls -80 to -90 dBm "critical". The owner's threshold of -75 dBm sits above that band.

## 4. What the code does today

Desk reading of `main` at f73f9f69. Of the files cited here, only `myhome/daemon/run.go` has changed on
`main` since (checked 2026-12-27).

### 4.1 Setup and Wi-Fi writes

- `myhome/ctl/shelly/setup/main.go:38-45` declares `--sta-essid`, `--sta-passwd`, `--sta1-essid`,
  `--sta1-passwd` and `--ap-passwd`. Lines 150-210 write them before core setup. With
  `--ap-passwd`, lines 191-196 set the AP name to the device id, enable the AP **and the range
  extender** on every device the command matches.
- `internal/myhome/shelly/setup/setup.go:61-134` (`SetupDeviceWithWifi`) duplicates the same
  logic for the daemon's `device.setup` RPC (`myhome/devices/impl/manager.go:229-247`).
  `DeviceSetupParams` (`internal/myhome/device.go:310-318`) carries the Wi-Fi passwords **as RPC
  parameters over the MQTT broker**, in clear, to any subscriber of `myhome/rpc`.
- `SetupDeviceWithWifi` then writes the config over whatever channel `selectChannel` returns
  (`setup.go:63`, `setup.go:123`). For a device known only by its id that is MQTT, so the password
  crosses the broker a second time, on the device's own RPC topic.
- `myhome/ctl/shelly/wifi/config.go:90-100` puts one `--password` on `sta`, `sta1` and `ap` (#694).
- `SetupDevice` (`setup.go:170-349`) order: system config, firmware updates (`setup.go:239`),
  Matter, MQTT broker (`setup.go:257-272`), reboot if required (`setup.go:274`), `watchdog.js`,
  auto-update job, setup marker. Its channel choice is HTTP when the device has an address, else
  MQTT (`setup.go:137-158`).
- The broker address written to a device is an IP, not a `.local` name, whenever a resolver is
  set or the daemon's `DeviceServer()` is used (`setup.go:400-423`,
  `myhome/devices/impl/manager.go:346-372`). That matters behind a Shelly AP, where mDNS does
  not work.

### 4.2 Daemon auto-setup and reconcile

- `myhome/devices/impl/manager.go:418-431` runs auto-setup for any device with no `Info`, and
  `triggerAutoSetup` (`manager.go:441-505`) calls `SetupDevice` without Wi-Fi. A daemon with an
  empty database treats every device as new (#700).
- `ReconcileConfig` (`setup.go:484-529`) never touches Wi-Fi. The reconcile loop skips a device
  with no known host (`manager.go:810-813`).

### 4.3 Defects that block this design

[DESK], each to confirm with a unit test, against the documented JSON where it applies:

1. `wifi.Status` (`pkg/shelly/wifi/types.go:6-10`) decodes `ip` and `strength`. The firmware sends
   `sta_ip` and `rssi`, plus `status`, `bssid`, `channel` and `ap_client_count`, which are not
   decoded. So `status.Wifi.IP` is always empty and the daemon has no signal strength for any
   device.
2. `Device.Ip()` (`pkg/shelly/device.go:337-346`) is a getter that writes: it overwrites `Host_`
   with `ParseIP(status.Wifi.IP)`, which is `nil` because of defect 1. `Device.String()` calls it
   (`device.go:601-608`), so formatting a Wi-Fi device into a log line can clear its known address.
3. `STA` (`types.go:38-46`) uses JSON `gateway` where the firmware uses `gw`, and lacks `ipv4mode`
   and `nameserver`.
4. `Enable bool` with `omitempty` (`types.go:30`, `types.go:39`) and `RangeExtender.Enable`
   (`types.go:25`) drop `false` when encoding. Setup cannot disable `sta1`, the AP or the range
   extender. `SSID` has no `omitempty` (`types.go:31`, `types.go:40`), so a config that changes only
   `enable` would also send an empty name.
5. `APClient.MPort` is commented "mDNS port" (`types.go:97`). The docs say it is the NAT port
   mapped to the client's port 80.
6. The in-memory device holds an IP where it should hold a name (section 4.5).
7. Passwords reach the logs. The HTTP channel logs the whole request body at info level
   (`pkg/shelly/shttp/channel.go:196`), the RPC client logs its parameters
   (`internal/myhome/client.go:194`), the RPC server logs the raw message
   (`internal/myhome/server.go:57`), and the MQTT client logs each published payload
   (`myhome/mqtt/client.go:673`). When a device is unreachable, the parameters are logged at
   **error** level (`pkg/shelly/registrar.go:37`), which is on by default.
8. The SFR router never forgets an old address: `refresh` deletes from its `ips` and `names` maps
   with the MAC as key (`internal/myhome/sfr/router.go:98-100`), which matches nothing in either.
   Lookup by MAC is not affected. Lookup by name can return a machine that has left.

### 4.4 Secrets and configuration

- Only the daemon reads `myhome.yaml` and `MYHOME_*` variables through Viper
  (`myhome/daemon/run.go:135-136`, key replacer `.` to `_`). `ctl` reads neither.
- Secrets live in `/var/lib/myhome/.env` (`linux/systemd/myhome.service:37`), owner-edited. The
  existing pattern is one getter per secret, never a flag (`run.go:363-428`).

Consequence: **if the passwords live in the daemon's secrets file, the daemon must perform every
Wi-Fi write that needs one.** The CLI sends labels, never passwords.

### 4.5 Device addressing

**In the database.** #252 asked for names instead of IPs. PR #340 implemented most of it and was
merged on 2026-07-13; the issue is still open. What exists:

- `devices.host` is a `TEXT` column, mapped to `DeviceSummary.Host_ string`
  (`internal/myhome/device.go:30`).
- Each daemon start rewrites a literal IP in that column to `<id>.local`
  (`migrateHostsToHostnames`, `myhome/storage/db.go:147`).
- Discovery and refresh deliberately do not copy an address into it (`internal/myhome/device.go`,
  comments on `NewDeviceFromImpl`, `Refresh` and `WithZeroConfEntry`).
- The daemon installs a resolver (`myhome/devices/impl/manager.go:311-316`): the SFR box's table by
  MAC, then mDNS by device id.

What is left:

| Gap | Where |
|---|---|
| The in-memory device holds a `net.IP`, not a name. | `pkg/shelly/device.go:137` |
| A stored name is dropped: `UpdateHost` ignores anything that is not an IP. | `device.go:315-327`, called from `NewDeviceFromSummary` (`device.go:701`) |
| No code stores a name for a newly found device, so `host` stays empty. `WithHost` has no caller. | `internal/myhome/device.go:167` |
| `device.update` stores the host it is given. `db import` uses it, so an old dump can put an IP back until the next restart. | `manager.go:1006-1020`, `internal/myhome/dbdump.go:208`, `myhome/ctl/db/pull.go:120` |
| `ctl` installs no resolver, and turns a `.local` name into an IP at once. | `internal/myhome/client.go:87-104` |

**Behind a Shelly AP.** The code supports neither way of reaching such a device over HTTP:

- **Trampoline: not supported.** `HTTP.GET` and `HTTP.POST` are registered as RPC methods
  (`pkg/shelly/shttp/ops.go:21-37`) but no Go code calls them on a device. `model.Host` has
  no `Via()` (`internal/myhome/model/router.go:15-21`), and the channels are default, HTTP, MQTT and UDP
  (`pkg/shelly/types/types.go:86-92`), with no relay. #336 is open and none of it is built.
- **Mapped port: not supported.** `mport` is decoded (`pkg/shelly/wifi/types.go:97`) and printed by
  `ctl shelly wifi list-clients`. Nothing dials it. `formatHost` would accept `host:port`
  (`pkg/shelly/shttp/channel.go:30-38`), but a `net.IP` cannot hold a port.

The client is not expected in the SFR box's table, where only its parent has a lease, and mDNS is
link-local and does not cross the NAT. So the daemon has no address for it and uses MQTT, once the
device is on the broker.

## 5. Data model

### 5.1 Daemon configuration (`myhome.yaml`, local to the NAS)

```yaml
wifi:
  # Main access points, any number. The label is what logs, CLI output, issues and the
  # devices table use; the SSID stays in this local file.
  access_points:
    - label: indoor
      ssid: "<local only>"
    - label: outdoor-1
      ssid: "<local only>"
  min_rssi: -75             # "decent quality" threshold, dBm
  scans: 3                  # median of N scans
  scan_spacing: 5s          # pause between scans (E3 may change it)
  roam_margin_db: 5         # threshold = weaker chosen AP - margin
  roam_min: -90             # clamp
  roam_max: -70             # clamp
  roam_interval: 60         # written as roam.interval; firmware default
  shelly_ap_max_clients: 5  # KB figure, not measured
  shelly_ap_excluded: []    # device ids that may never be a Shelly AP (gate devices)
  confirm_timeout: 90s      # time for the device to come back on the planned network (E2)
  strand_timeout: 5m        # after this, report the device as stranded
```

The pool device (`options.Flags.PoolDeviceID`, `myhome/ctl/options/options.go:102`) is always
excluded as a Shelly AP, in addition to `shelly_ap_excluded`.

Every option follows the four-file rule: `options.go`, `run.go`, `docs/configuration.md`,
`myhome-example.yaml` (the example file shows placeholders, never a real name).

### 5.2 Secrets (`/var/lib/myhome/.env`)

- `MYHOME_WIFI_AP_<LABEL>_PASSWORD`, one per main AP, with the label upper-cased and `-` turned
  into `_` (`outdoor-1` gives `MYHOME_WIFI_AP_OUTDOOR_1_PASSWORD`). Read with `os.Getenv` for each
  configured label: Viper's automatic binding does not reach into lists.
- `MYHOME_WIFI_SHELLY_AP_PASSWORD`: the single house password for every Shelly AP.

The daemon refuses to plan for an AP whose password is missing, and says which variable is unset.
`dpkg-reconfigure` does not prompt for these, because the list has variable length: the owner edits
`.env` by hand, as the project rules already require.

### 5.3 Devices table

Two columns on `devices` (`myhome/storage/db.go:63-76`), added with the `COUNT(*)` migration
pattern used for `room_id` (`db.go:111-128`):

| Column | Type | Meaning |
|---|---|---|
| `wifi_ap` | `INTEGER DEFAULT 0` | 1 when the owner has made this device a Shelly AP. |
| `wifi_ap_ssid` | `TEXT DEFAULT ''` | The AP's network name, as read back from `WiFi.GetConfig` after enabling. |

No password. The name is re-read on each check (section 8.9) because firmware can change it
(changelog 2.2.1).

### 5.4 Names in the database, addresses in a cache

**Stored** in `devices.host`: a name, never an IP. No schema change is needed.

- The mDNS host name (`entry.HostName` without its final dot, normally `<id>.local`) as soon as the
  device is seen by mDNS.
- Otherwise the name in the main router's record for the device's MAC, if no other device has that
  name. The cache treats two devices with the same `host` as one device
  (`myhome/devices/cache.go:110`), so a duplicate name must not be stored.
- `SetDevice` refuses to store a literal IP and writes `<id>.local` instead. That covers
  `device.update` and `db import`. `db export` then contains names only.

**Cached**, in memory only and never exported: the address, its source (router, mDNS, status), and
the time it was learned. `Device.Host_ net.IP` is replaced by a name and a separate address entry.
The entry has an optional port, unused until phase 8. A failed dial drops the entry and resolves
again, as `shttp` does today (`channel.go:75-83`).

**Resolution**, by where the device is:

| Device | How the daemon finds it |
|---|---|
| On a main AP | Router table by MAC, then the stored name (`.local` through mDNS, a bare name through the router), then `<id>` through mDNS. |
| Behind a Shelly AP | No lookup. The last pushed `wifi.ssid` is the `wifi_ap_ssid` of a marked device, so the daemon goes straight to MQTT and does not wait for an mDNS timeout. The stored name is kept: it is valid again when the device returns to a main AP. |
| No status yet | As on a main AP. |

**The status fix feeds only the cache.** Once defect 1 is fixed, `sta_ip` may fill the address entry.
`rssi`, `ssid`, `bssid` and `ap_client_count` stay in the in-memory status. None of them is written
to the `devices` table.

**Off-subnet guard.** Without a guard, a client behind a Shelly AP would report a `192.168.33.x`
address, `IsHttpReady()` would accept it because it only tests for a non-empty host
(`pkg/shelly/device.go:425-426`, with a FIXME asking for this check), and each HTTP call would have
to fail first. The cache therefore accepts a status address only if it is in one of the daemon's
own subnets. `pkg/shelly` must not import the application, so the check is injected next to
`SetHostResolver`. `IsSameNetwork` (`internal/myhome/net/mynet.go:50`) is a starting point, but it
assumes the class-based default mask and should read the interface's mask instead. With no check
installed, status addresses are ignored. An address the user typed is not checked.

### 5.5 Nothing else is stored

Scan results and plans are not persisted, apart from the before-state backup files (section 7.1),
from which `sta_ip` is removed. Which AP a device is on over time is #707's job.

## 6. Selection

### 6.1 Scan aggregation

1. Run `WiFi.Scan` `scans` times, `scan_spacing` apart, over the channel setup uses.
2. In each scan, keep only rows whose SSID is a configured main AP, or the AP name of a marked
   Shelly AP (`wifi_ap = 1`). Several rows with one SSID (several BSSIDs or channels) collapse to
   their **strongest** row in that scan.
3. A network missing from a scan counts as -100 dBm for that scan. The firmware hides anything at
   or below about -85 dBm and returns at most 20 rows, so absence is a weak signal, not a
   reading.
4. The network's value is the **median** of its per-scan values. With 3 scans, a network seen once
   has a median of -100 and does not qualify.
5. A network qualifies if its median is at least `min_rssi`.

BSSIDs are used only inside one run and are never logged above debug level or stored.

### 6.2 Candidates

- **Main AP**: a configured entry with a password.
- **Shelly AP**: a device with `wifi_ap = 1`, firmware 2.0.0 or later, not excluded, currently
  online, **connected to a main AP** (its last pushed `wifi.ssid` is a configured main AP: one hop),
  and with `ap_client_count < shelly_ap_max_clients`. The parent's state comes from the status the
  daemon already holds in memory (Rule 3: no polling). If that status is missing, the parent is
  not a candidate.
- Ranking of Shelly APs, per the owner: the new device's median signal to the Shelly AP, then the
  parent's own signal to its main AP, then fewest clients.

### 6.3 Decision

```mermaid
flowchart TD
  S[3 scans, median per network] --> Q{How many main APs<br/>at or above min_rssi?}
  Q -->|2 or more| A[sta = strongest main AP<br/>sta1 = next strongest main AP]
  Q -->|exactly 1| B{A qualifying Shelly AP?}
  B -->|yes| B1[sta = the main AP<br/>sta1 = best Shelly AP]
  B -->|no| B2[sta = the main AP<br/>sta1 = best other main AP, even weak]
  Q -->|0| C{A qualifying Shelly AP?}
  C -->|yes| C1[sta = best Shelly AP<br/>sta1 = strongest main AP, even weak]
  C -->|no| N[Change nothing, report]
  A --> R[roam.rssi_thr = weaker of sta, sta1 minus margin<br/>clamped to -90..-70]
  B1 --> R
  B2 --> R
  C1 --> R
```

Details the decisions leave open, settled here:

- **"Even weak"**: the strongest main AP by median, which may be -100 (not seen). The plan may name
  a network the scans did not see.
- **A Shelly AP never uses another Shelly AP.** For a device with `wifi_ap = 1`, only main APs are
  candidates, for both `sta` and `sta1`. Otherwise its fallback would create a second hop.
- **Roaming threshold**: computed from the chosen networks that the scans saw (median above
  -100). If only `sta` was seen, use `sta` minus the margin. Example: `sta` -55, `sta1` -72:
  -77. `sta` -60, `sta1` not seen: -65, clamped to -70.
- **Tie**: equal medians are broken by label order in the configuration, so a plan is
  reproducible.
- **No change needed**: if the plan matches the current `sta`/`sta1` SSIDs and roaming values,
  nothing is written. Passwords cannot be read back, so a wrong stored password shows only as a
  device that does not connect.

### 6.4 Where it runs

The selection is a pure Go function (`internal/myhome/wifi`, no device I/O), with table-driven
tests covering every branch above. The daemon calls it, because it holds the secrets and the
parents' status. Nothing runs on the device beyond `WiFi.Scan`, a firmware RPC that uses no script
heap. E3 still measures `ram_free` around scans on the smallest target, as #978 asks.

## 7. Applying a plan without stranding the device (point 2)

### 7.1 Rules

- **Passwords go only over HTTP, and only to a directly reachable device.** Directly reachable means
  that the device's current network is a configured main AP and that the daemon has just read
  `Shelly.GetDeviceInfo` from its address and found the expected device id. The id check matters
  because a cached address may by now belong to another machine.
- **No fallback to MQTT for a password.** On the broker every subscriber could read it. The write
  names the HTTP channel explicitly and fails if HTTP is not available. `Device.Channel` already
  behaves that way for an explicit HTTP request (`pkg/shelly/device.go:463-482`).
- **Commands without a password may use MQTT**: status, config reads, scans, and a config change that
  carries no `pass`, such as disabling the device's AP.
- **One working network stays configured until the new one is confirmed.** The network the device
  is on now (`C`, from `WiFi.GetStatus.ssid`) is kept as `sta1` until the device is confirmed on the
  planned primary `P`.
- **Precondition**: `C` is a main AP whose password the daemon holds. Otherwise the daemon could not
  rebuild the configuration after a failure, so it refuses and reports. A device whose `C` is a
  Shelly AP is handled in section 8.3.
- **Before-state first**: `WiFi.GetConfig`, `WiFi.GetStatus` and `Shelly.GetDeviceInfo` are saved
  to `/var/lib/myhome/wifi-backup/<device-id>-<unix-ts>.json` (mode 0600) before any write. The
  firmware does not return passwords, so the file holds none.
- Verification after the reconnect uses whichever path answers, HTTP or MQTT, because
  `WiFi.GetStatus` carries no secret.

### 7.2 Sequence

`P` is the planned primary and `B` the planned backup.

```mermaid
sequenceDiagram
  participant CLI as ctl
  participant D as daemon
  participant Dev as device
  CLI->>D: wifi.plan(device)
  D->>Dev: WiFi.GetStatus, WiFi.GetConfig, 3x WiFi.Scan
  D-->>CLI: plan id, labels, medians, roam, no secrets
  CLI->>D: wifi.apply(device, plan id)
  D->>D: check direct reachability, save before-state
  opt P is a Shelly AP and C differs from B
    D->>Dev: Stage 0 (HTTP) sta=B, sta1=C, then confirm on B
    Note over D: B becomes the current network C
  end
  D->>Dev: Stage 1 (HTTP) sta=P, sta1=C (or B if C=P), roam
  Note over Dev: reconnects about 1 s later
  D->>Dev: poll WiFi.GetStatus until confirm_timeout
  alt on P and confirmed
    opt C differs from P and B
      D->>Dev: Stage 2 (HTTP) sta1=B, then confirm still on P
    end
    D->>Dev: Stage 3 AP handling, no password (section 8.8)
    D-->>CLI: applied
  else on C (P failed)
    D->>Dev: rollback (HTTP) sta=C, sta1=before-state sta1 if known else disabled
    D-->>CLI: rolled back, reason
  else unreachable after strand_timeout
    D-->>CLI: STRANDED, recovery steps
  end
```

**When `P` is a Shelly AP**, the device leaves the daemon's direct reach at stage 1, so every password
must be written before that. Stage 0 exists for this: it moves the device to the planned backup `B`,
a main AP, while HTTP still works. Stage 1 then writes the final pair, and stage 2 is never needed.
If the device does not hold `B`, it falls back to `C`, and the daemon keeps `C` as the backup and
says so. Verification and stage 3 go over MQTT. This needs the device on the broker, so core setup
runs first. If `P` fails, the device falls back to a main AP and the rollback is an ordinary HTTP
write.

The daemon keeps the plan in memory for 10 minutes under the id it returned. `wifi.apply` writes
exactly that plan. It refuses if the plan has expired, or if the device's network or Wi-Fi
configuration has changed since. It does not scan again, because a 1 dB change would give a
different threshold from the one shown.

### 7.3 Confirmation

Confirmed means: `status` is `got ip`, `ssid` is that of the network being confirmed, and the signal
is no more than 5 dB under `min_rssi` (the reading moves). Stage 0 skips the signal test, because `B`
may be weak. The device must still be there after a 60 s
stability window. `confirm_timeout` (default 90 s) is a placeholder until E2 measures how long a
reconnect and a fallback take.

### 7.4 Recovery when stranded

If the device answers on no path after `strand_timeout`, the daemon reports it as stranded and
keeps watching for it on the broker (it reappears there if the firmware falls back to `sta1`). The
report gives the backup file path and the manual recovery: join the device's own AP if it is still
enabled (section 8.8), otherwise a factory reset with the button, then `setup` again.

## 8. The numbered points of #978

### 8.1 What roaming really does

Not documented beyond "trigger the access point roaming" and "scan for better access points"
(section 3). The one repository observation (a return from fallback to primary after ~8 h without
a reboot) has no known mechanism. **Experiment E1** settles it. Until E1 reports:

- the design writes `roam.rssi_thr` and `roam.interval` as decided. The threshold stays within 10 dB
  of the firmware default of -80, and the interval is the default;
- nothing relies on roaming to bring a device back to `sta`. The check command (section 8.9)
  reports any device sitting on its `sta1`, using the status the daemon receives (after defect 1
  is fixed) and #707's connected-AP events.

If E1 shows that roaming never crosses network names, two follow-ups become possible. Both are
outside this issue and need the owner: a daemon-side nudge (rewrite the config to force a
reconnect when a device sits on `sta1` while `sta` is strong), or the same network name on both
main APs so that the firmware's roaming applies.

### 8.2 Not stranding the device

Section 7.

### 8.3 Behind a Shelly AP, the device is NAT'd

Neither HTTP path exists in the code (section 4.5). The options:

| Option | How | To build | Password exposure | Firmware support |
|---|---|---|---|---|
| A. Mapped port | Daemon calls `http://<parent>:<mport>/rpc/...` | Address with a port; lookup of the client's MAC in the parent's `WiFi.ListAPClients`; refresh after a reconnect | HTTP on the home LAN, as for a direct write | `mport` documented; the path is unverified (E4) |
| B. Trampoline | Daemon asks the parent to run `HTTP.POST` to the client | #336: `Via()`, a relay channel, wrapping and unwrapping of requests and responses, the 8192-byte request limit | Depends on how the daemon talks to the parent, see below | `HTTP.POST` documented; calling a client of the parent's own AP is unverified (E4) |
| C. Neither | Assign the device while it is on a main AP, then use MQTT for commands without a password | Stage 0 (section 7.2) | None: no password is sent to a NAT'd device | Fallback to `sta1` is documented |

**Exposure through the trampoline.** #336 suggests sending the relay command to the parent
"over the gateway's own already-working channel, e.g. MQTT". The command contains the client's request, so the client's
Wi-Fi password would be readable by every broker subscriber. That breaks the rule in section 7.1. The
parent is itself on a main AP, so the daemon could send it the same command over HTTP and keep the
password off the broker. A trampoline used for passwords would have to require HTTP on that first leg
and have no fallback to MQTT.

**Recommendation: option C.** The daemon never writes a password to a device behind a Shelly AP. No
feature in phases 0 to 7 needs option A or B. Option A is phase 8: optional, and only if E4 shows
that it works. It could then lift the restriction, since the write is HTTP all the way. Option B
stays in #336, to be built only if A fails and the need remains.

**What setup does meanwhile**, for a device already behind a Shelly AP:

- **On the broker**: core setup runs over MQTT, as today. The Wi-Fi step scans and prints the plan,
  writes nothing, and says why: "behind a Shelly AP: Wi-Fi not changed". Setup still succeeds.
- **Not on the broker**: the daemon and `ctl` cannot reach it. The user joins the device to a main AP
  with the Shelly app or its web page, then runs `setup`.

**Bringing a device back.** To change its Wi-Fi, the device must return to a main AP. The user can do
that by hand. The daemon might do it without a password, by disabling over MQTT the slot that names
the Shelly AP, so that the device moves to its other slot, a main AP. This "recall" is unverified
(E7). It can strand the device if that main AP is out of reach, so it runs only from
`wifi check --apply`, after a confirmation, and only if a scan has just seen that main AP. Until E7
passes, `wifi check` only reports.

Other functions, for a client behind a Shelly AP:

| Function | Behaviour |
|---|---|
| Reboot wait (`setup.go:427-471`) | Works over MQTT once the device is on the broker. |
| Firmware update | The extender gives internet access [DOC]. E4 checks `Shelly.CheckForUpdate`. |
| MQTT | The client opens the connection, so NAT is no obstacle. The broker address must be an IP (section 4.1). |
| Script UDP debug | Outbound UDP through NAT should work. E4 checks. |
| Reconcile loop | Skipped: no address (`manager.go:810`). Accepted as a degraded mode. |
| Device web page through the daemon's proxy | Not available until phase 8. |

### 8.4 Losing a parent

- A client keeps running its local automations (scripts, input to output) without Wi-Fi.
  Broker-dependent flows pause (Rule 2).
- When the parent is off or rebooting, the client cannot connect to `sta` and falls back to `sta1`
  [DOC]. Whether it comes back when the parent returns is E1's question.
- Parents reboot on firmware updates, at a random time between 03:00 and 05:00
  (`setup.go:625-692`). A client may then sit on its backup until it returns (E1).
- A moved parent changes the client's signal. The check command re-plans.
- Client limit: 5 per Shelly AP [KB], not measured. The planner never assigns a client to a parent
  at or above `shelly_ap_max_clients`. E5 measures the limit if spare devices allow.
- One hop: the planner only accepts a parent whose last pushed `wifi.ssid` is a main AP. A parent
  that itself fell back to a Shelly AP stops being a candidate. Existing clients are not moved
  automatically. The check command reports them.
- If a client's parent is gone for good and its main AP backup is out of reach, the daemon cannot
  help: recovery is by hand (section 7.4).

### 8.5 Daemon auto-setup

**Auto-setup never scans and never writes Wi-Fi.** It runs without anyone watching, possibly on
every device at once (#700). A scan disturbs the device (E3), and a Wi-Fi write can strand it. The
Wi-Fi step runs only from `ctl shelly setup` and `ctl shelly wifi check`, through the daemon's
`wifi.plan` / `wifi.apply` RPC. `SetupDeviceWithWifi`, `WifiConfig` and the password fields of
`DeviceSetupParams` are removed.

### 8.6 Nothing qualifies

Leave the configuration as it is, write nothing, and report the medians by label. `ctl shelly setup`
prints a warning and goes on with the rest of setup, because the device is reachable on its current
network. `wifi check` lists the device under "no qualifying network".

### 8.7 Scan details

- Several BSSIDs or channels per name: collapse to the strongest per scan (section 6.1).
- Noise: median of 3, with absence counted as -100.
- Firmware limits: at most 20 results, hidden networks and anything at or below about -85 dBm
  filtered (changelog 1.5.0). If the main APs are hidden networks, scanning cannot see them: the
  planner then treats them as not seen. The design assumes both broadcast their name (O4, checked by
  E0).
- Disturbance and cost: E3, on the smallest target. Scans are done one device at a time, never on
  several devices at once.

### 8.8 The device's own AP when the device is not a Shelly AP

A factory device broadcasts an open AP [DOC example: `"is_open": true, "enable": true`]. An open
AP on a device on the house network is an unauthenticated way in. A secured one on every device
adds beacons on the house channel. Setup's stage 3 therefore **disables the AP and the range
extender** on a device with `wifi_ap = 0`, after the Wi-Fi is confirmed (needs defect 4 fixed).
The owner accepted the cost (O2): a device stranded later can only be recovered by a factory reset.
The command carries no password, so it may go over MQTT to a device that has just moved behind a
Shelly AP.

`--ap-passwd` disappears. A device becomes a Shelly AP only through `ctl shelly wifi ap enable
<device>` (section 8.9).

### 8.9 Commands

- `ctl shelly setup <device>`: core setup as today (`SetupDevice`), then, if a daemon answers,
  `wifi.plan` and `wifi.apply` without asking for a **new** device (setup is the confirmation).
  The Wi-Fi flags go away. With no daemon, the Wi-Fi step is skipped with a message.
- `ctl shelly wifi check [<pattern>]`: for each matched device, one at a time, prints current
  `sta`/`sta1`/roaming by label, the connected network, the medians, the plan and the differences
  ("on backup", "primary drift", "roaming drift", "AP open", "behind a Shelly AP", "behind a Shelly
  AP that is no longer on a main AP"). With `--apply`, asks for confirmation for each device before `wifi.apply`.
  Without it, writes nothing. The pool and the `shelly_ap_excluded` devices get an extra
  confirmation line.
- `ctl shelly wifi ap enable|disable <device>`: checks the device is Gen2+, has a
  `range_extender` in its `WiFi.GetConfig` (proxy for mains power, since the firmware offers it
  only on non-battery devices), is not excluded, and is on a main AP. Then the daemon writes
  `ap.enable`, `ap.pass` (house password), `ap.range_extender.enable`, keeps the default name, reads
  it back and records `wifi_ap` and `wifi_ap_ssid`.
- `ctl shelly wifi config` loses `--password`; it takes labels (`--sta indoor --sta1 outdoor-1`) and
  goes through `wifi.apply`.

CLI output and logs show labels. SSIDs appear only at debug level, BSSIDs never above debug.
Passwords never appear: the plan and outcome types hold labels. The transport logs of defect 7 must
stop printing request bodies and parameters, since a safe formatter on the config type does not help
once the request is encoded.

### 8.10 New devices still on their factory AP (later)

The decided starting state is a device already on the home Wi-Fi (owner's app or web UI, as
today). A device still on its factory AP needs a machine joined to that AP, which normally cannot
reach the daemon holding the passwords. The owner decided to keep that manual first step (O3).

## 9. Experiments

None of these has been run. The owner approved them **in principle, on spare devices only, never on
the pool pump or the gate devices** (O5). Before any run, the owner must still name the test device
and the hours: network configuration is not a standing authorization
(`.claude/skills/shelly/references/field-discipline.md`, "Not authorized"). Results go into this
document and #978 as they are obtained.

Common rules: one experiment per device at a time; spare, mains-powered Gen2+ devices that serve no
function in the house; the test device keeps its own AP enabled **with a password** during the
experiment as a recovery path, except where E6 turns it off; capture before-state first.

**E0** (owner's check, no configuration change) verifies two assumptions: both main APs broadcast
their network name (O4), and both bridge onto the home LAN, with the same subnet and DHCP server, so
that a device stays directly reachable when it moves between them.

**Before-state capture (all experiments)**: `WiFi.GetConfig`, `WiFi.GetStatus`, `Sys.GetStatus`,
`Shelly.GetDeviceInfo` to a local file outside the repository. Write down which known networks the
current `sta` and `sta1` names correspond to, so their passwords can be re-entered.

**Recovery (all experiments)**: re-apply the captured `sta`/`sta1`/`roam`/`ap` with the known
passwords over HTTP. If the device is unreachable: join its own AP (`192.168.33.1`) and restore.
Otherwise factory reset and `ctl shelly setup`.

Using **Shelly APs as controllable test networks** avoids touching the house APs: a spare Shelly
with AP and range extender on can be powered off at will.

### E1. Fallback and roaming

- **Devices**: test device T; two spare Shellys X and Y as Shelly APs, connected to the indoor AP.
- **Steps**:
  1. Fallback: T `sta` = X, `sta1` = indoor AP, `roam` = (-80, 60). Confirm T on X. Power X off.
     Record the time until T reports `ssid` = indoor (`WiFi.GetStatus` every 10 s over HTTP).
  2. Return: power X back on. Watch for 30 min. Does T return to X? When?
  3. Repeat 2 with `rssi_thr` above T's current signal on the indoor AP (for example -40), so the
     threshold is "reached" while on `sta1`. Does T move to `sta`?
  4. Repeat 2 with `interval` = 0.
  5. Same name, two BSSIDs: give X and Y the same AP name and password. T `sta` = that name. Move T
     closer to Y than X. With a threshold above the X signal, does T move to Y without a
     disconnect (watch `bssid`)?
- **Expected**: step 1 is documented (fallback). Steps 2-5 are open: record what happens.
- **Decides**: whether roaming crosses network names (8.1), whether a client returns to a
  rebooted parent (8.4), and `confirm_timeout`.

### E2. Write sequence timing

- **Device**: T, with X as a Shelly AP.
- **Steps**: (a) write only `sta1` and see whether T reconnects (watch `sta_ip`, `bssid`, a ping to
  T). (b) Write `sta` with the network T is already on: time until `got ip`, and whether the address
  changes. (c) Write `sta` = X with a **wrong** password and `sta1` = indoor: time until T is on
  `sta1`. (d) Write `sta` = a name not on air: same measurement. (e) Check `restart_required` in
  every answer.
- **Expected**: (b) reconnect about 1 s after the write [DOC]. The rest is unknown.
- **Decides**: whether stage 2 needs its own verification, `confirm_timeout`, `strand_timeout`.

### E3. Scan cost on the smallest target

- **Device**: a spare of the smallest-RAM class installed (for example a Mini Gen3).
  Reboot first (`mem_peak` is a device-wide high-water mark).
- **Steps**: 3 scans 5 s apart over HTTP. Record each call's duration, `ram_free` before and after,
  the result count, duplicate names, whether T's own network appears, whether the broker connection
  drops (`<id>/online`, events). Then repeat on a Shelly AP with a client connected, and watch the
  client.
- **Expected**: nothing documented.
- **Decides**: `scan_spacing`, the RPC timeout for scans, and whether scanning a Shelly AP is safe
  for its clients.

### E4. Reaching a client behind a Shelly AP

- **Devices**: T as a client of X, both on firmware 2.0.0 or later.
- **Steps**:
  1. Mapped port: read `WiFi.ListAPClients` on X, then call
     `http://<X address>:<mport>/rpc/Shelly.GetDeviceInfo` from a machine on the home LAN. Check that
     the answer carries T's id.
  2. Reboot T, then X. Read `mport` again each time: does it change?
  3. Trampoline, for information: over HTTP, ask X to run `HTTP.GET` on
     `http://<T address>/rpc/Shelly.GetDeviceInfo`. Watch the broker: does X publish anything about
     the request? Use no real password.
  4. T on the broker: `WiFi.GetStatus`, `WiFi.Scan`, `Shelly.CheckForUpdate`. Record T's `sta_ip` to
     confirm the client subnet.
  5. UDP debug from T to a workstation. Then turn debug off, as the project rules require.
- **Expected**: step 1 answers [DOC + FIELD]. The rest is unknown.
- **Decides**: step 1 decides whether phase 8 can be built. Step 4 gates phase 7.

### E5. Client limit (optional)

- **Devices**: X and as many spare devices as available, up to 6.
- **Steps**: connect them one by one; record `ap_client_count`, and whether the sixth is refused.
- **Expected**: 5 [KB].

### E6. Factory AP behaviour

- **Device**: T.
- **Steps**: with T on the indoor AP, read whether its AP is still up. Disable the AP; power X off
  with T on X and no `sta1`; check whether T's AP comes back.
- **Decides**: the recovery text in 7.4, now that O2 is decided.

### E7. Recall without a password

- **Devices**: T with `sta` = X and `sta1` = indoor AP, on the broker.
- **Steps**: (a) with T on X, send over MQTT a `WiFi.SetConfig` holding only `sta.enable = false`.
  Does the device accept it, and does T join the indoor AP? How long does it take? (b) Send only
  `sta.enable = true`: does T join X again with its stored password? (c) Send only
  `ap.enable = false`: is it accepted, and does T stay connected?
- **Expected**: unknown.
- **Decides**: whether `wifi check --apply` may recall a device (8.3), and whether stage 3 can run
  over MQTT.

## 10. Where this design adds to the decisions

None of the owner's decisions is unworkable. These details were not covered, or the code forces a
choice:

1. **Wi-Fi writes run in the daemon**, because only the daemon reads the secrets file (4.4). The
   CLI only sends labels.
2. **Passwords go over HTTP only, to directly reachable devices only** (7.1). Today's `device.setup`
   RPC carries them over the broker. A device behind a Shelly AP therefore gets none (8.3).
3. **The scan hides networks at or below about -85 dBm** (changelog 1.5.0). "Another main AP even
   if weak" may therefore be a network the scan cannot see. The design writes it anyway.
4. **The one-hop rule is stricter than the firmware**, which supports chains since 2.0.0. Both ends
   need firmware 2.0.0 or later.
5. **Auto-setup does not touch Wi-Fi** (8.5).
6. **A Shelly AP's own backup is always a main AP** (6.3), or its fallback would add a second hop.

## 11. Phases

Each phase is implemented and tested on its own.

| Phase | Content | Tests | Gate |
|---|---|---|---|
| 0 | Addressing (5.4): the in-memory device holds a name and a cached address; the mDNS or router name is stored; `SetDevice` refuses an IP; off-subnet guard; `ctl` keeps the name and installs an mDNS resolver. Defects 2, 6 and 8. | A name survives save, load, export and import; an imported IP is not stored; duplicate router names; guard; `String()` leaves the address alone. | None. Side-instance check before release. |
| 1 | `pkg/shelly/wifi` types: defects 1, 3, 4 and 5. `sta_ip` goes to the cache only. | Decode the documented JSON; encode `enable: false`; encode a change without `ssid`. | Phase 0, or `sta_ip` would reach an unguarded host. |
| 2 | Config and secrets (5.1, 5.2); remove the Wi-Fi flags from `setup`, `--password` from `wifi config`, and the password fields from `DeviceSetupParams`. Defect 7. | Config parsing with test values; no RPC type has a password field; a marker password never appears in the logs at any level. | None. |
| 3 | Selection (section 6) in `internal/myhome/wifi`. | Table tests: each branch of 6.3, ties, absent networks, clamps, a Shelly AP as the device. | None. |
| 4 | `wifi.plan` and `wifi.apply` with the staged apply (section 7), main APs only. `setup` calls them. | Fake device: confirm, rollback, strand, HTTP lost before a password write (must not use MQTT), wrong device id at the address. One live run on the test device. | Phases 0 to 3. E0. E2 for the timeouts. |
| 5 | `ctl shelly wifi check [--apply]`, without recall. | Fake fleet; live read-only run. | Phase 4. E3 for the scan cost. |
| 6 | Devices table columns; `ctl shelly wifi ap enable/disable`; stage 3 AP handling. | Migration; guards (excluded, battery, not on a main AP). | Phase 4. E6 for the recovery text. |
| 7 | Shelly APs in selection and apply: stage 0, verification over MQTT, the "behind a Shelly AP" report. Recall, if E7 passes. | Table tests; fake device for stage 0; assert that no password is sent once the device is behind a Shelly AP; live run with a test client. | Phases 5 and 6. E1, E4 step 4, E7. |
| 8, optional | Mapped port (8.3, option A), looked up on demand with `WiFi.ListAPClients`. | Unit tests; live run with the E4 devices. | Phase 7. E4 steps 1 and 2. |

Every experiment needs the owner to name the device and the hours first (O5).

**If E7 fails**, phase 7 can still be built without recall. If its step (c) fails, the AP of a device
going behind a Shelly AP can only be disabled over HTTP, so before the new Wi-Fi is confirmed. That
departs from O2 and would go back to the owner.

**Overlap with other issues**, so that nothing is built twice:

- **#252**: phase 0 is what #340 left undone. The column, its migration and the resolver chain exist
  and are kept. Track phase 0 under #252 and close #252 with it.
- **#336**: phase 0 gives the cached address an optional port, and phase 8 would cover #336's first
  case (a Shelly AP) without a relay. `Via()`, the relay channel and the second case stay in #336.
- **#707** needs defect 1 fixed as well. Whichever comes first does it.

Phase 0 touches `pkg/shelly/device.go` (137, 315-346, 425-447, 463-495, 601-608, 631-640, 701),
`pkg/shelly/types/types.go` (39-40, 49-82) and its `fake_device.go`,
`pkg/shelly/shttp/channel.go` (59-91), `pkg/shelly/mdns.go` (60-66), `internal/myhome/device.go`
(167-184, 253-285), `internal/myhome/client.go` (87-104), `internal/myhome/sfr/router.go` (85-103),
`internal/myhome/shelly/setup/setup.go` (441, 456), `myhome/storage/db.go` (207) and
`myhome/devices/impl/manager.go` (311-316, 508-526, 810).

## 12. Decisions from the review of PR #979

The owner accepted all the recommendations.

| # | Subject | Decision |
|---|---|---|
| O1 | Backup when a Shelly AP is primary | **Decided**: the strongest main AP, even weak. It does not depend on a second Shelly device. |
| O2 | Own AP of a device that is not a Shelly AP | **Decided**: disabled once the new Wi-Fi is confirmed. A stranded device then needs a factory reset. |
| O3 | Devices still on their factory AP | **Decided**: the user first puts the device on the home Wi-Fi with the Shelly app or web page, then runs `setup`. |
| O4 | Hidden network names | **Assumption**: both main APs broadcast their name. E0 verifies it before phase 4. |
| O5 | Experiments | **Approved in principle**, on spare devices only, never on the pool pump or the gate devices. The owner still has to name the test device and the hours before any run. |
| O6 | Device addressing | **Requirement**: store a host name, from mDNS or the main router's record. An IP belongs in a cache at most (5.4). |
| O7 | Device behind a Shelly AP | **Proposed**, to confirm with this revision: no password is written to it (8.3, option C). |
