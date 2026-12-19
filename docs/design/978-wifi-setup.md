# Wi-Fi selection during device setup (#978)

> Status: design, not implemented. Last updated 2026-12-19.
> Parent epic: #694. Related: #336 (devices behind a Shelly AP), #707 (connected-AP metric),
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
decisions did not cover.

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
| Reaching a client through NAT | DOC + FIELD | `WiFi.ListAPClients` returns per client `mac`, `ip`, `ip_static`, `mport`, `since`. `mport` is "the port used by NAT. It maps to port 80 of the client." Two community reports reach a client at `<parent ip>:<mport>` ([1](https://community.home-assistant.io/t/shelly-device-connection-via-shelly-ap/803317), [2](https://community.home-assistant.io/t/shelly-gen2-range-extender-support/519860)). Not tried here: experiment E4. |
| Client subnet | FIELD | Clients sit on `192.168.33.x` ([3](https://community.home-assistant.io/t/shelly-range-extender-does-it-work-for-other-devices/783328)); the docs only use `192.168.33.1` in examples. |
| Clients per Shelly AP | KB | "up to 5 devices per each device (GEN1 + GEN2)". Not in the API reference. Not measured. |
| Chained extenders | DOC (changelog 2.0.0) | "Range Extender: Fix chained setups" and "Fix unavailable AP on devices connected via Range Extender". Chains exist; the one-hop decision is stricter than the firmware. Firmware older than 2.0.0 had range-extender bugs: require 2.0.0 or later on both ends. |
| AP name may change | DOC (changelog 2.2.1) | Firmware 2.2.0 changed the device id, and with it the AP network name, on two device families; 2.2.1 reverted it. A stored AP name can go stale after a firmware update. |
| Factory AP after the station connects | UNVERIFIED | Whether a factory AP stays up, or comes back when the station link is lost. Experiment E6. |

Shelly's KB calls -80 to -90 dBm "critical". The owner's threshold of -75 dBm sits above that band.

## 4. What the code does today

Desk reading of `main` at f73f9f69.

### 4.1 Setup and Wi-Fi writes

- `myhome/ctl/shelly/setup/main.go:38-45` declares `--sta-essid`, `--sta-passwd`, `--sta1-essid`,
  `--sta1-passwd` and `--ap-passwd`. Lines 150-210 write them before core setup. With
  `--ap-passwd`, lines 191-196 set the AP name to the device id, enable the AP **and the range
  extender** on every device the command matches.
- `internal/myhome/shelly/setup/setup.go:61-134` (`SetupDeviceWithWifi`) duplicates the same
  logic for the daemon's `device.setup` RPC (`myhome/devices/impl/manager.go:229-247`).
  `DeviceSetupParams` (`internal/myhome/device.go:310-318`) carries the Wi-Fi passwords **as RPC
  parameters over the MQTT broker**, in clear, to any subscriber of `myhome/rpc`.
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

### 4.3 Defects in `pkg/shelly/wifi` that block this design

[DESK], each to confirm with a unit test against the documented JSON:

1. `wifi.Status` (`pkg/shelly/wifi/types.go:6-10`) decodes `ip` and `strength`. The firmware sends
   `sta_ip` and `rssi`, plus `status`, `bssid`, `channel` and `ap_client_count`, which are not
   decoded. So `status.Wifi.IP` is always empty, `Device.Refresh` never learns a host from Wi-Fi
   status (`pkg/shelly/device.go:255-257`), and the daemon has no signal strength for any device.
2. `Device.Ip()` (`pkg/shelly/device.go:338-347`) overwrites `Host_` with `ParseIP(status.Wifi.IP)`,
   which is `nil` because of defect 1, so calling it clears a known host.
3. `STA` (`types.go:38-46`) uses JSON `gateway` where the firmware uses `gw`, and lacks `ipv4mode`
   and `nameserver`.
4. `Enable bool` with `omitempty` (`types.go:30`, `types.go:39`) and `RangeExtender.Enable`
   (`types.go:25`) drop `false` when encoding. Setup cannot disable `sta1`, the AP or the range
   extender.
5. `APClient.MPort` is commented "mDNS port" (`types.go:97`). The docs say it is the NAT port
   mapped to the client's port 80.
6. `Device.Host_` is a `net.IP` (`pkg/shelly/device.go:137`) and `UpdateHost` rejects
   `host:port` (`device.go:315-327`). The HTTP channel itself already accepts `host:port`
   (`pkg/shelly/shttp/channel.go:30-38`). Reaching a client at `<parent>:<mport>` needs the device
   to hold a port.
7. Fixing defect 1 changes behaviour fleet-wide: the daemon would then learn `sta_ip`, and for a
   device behind a Shelly AP that is a `192.168.33.x` address it cannot dial. `IsHttpReady()` is
   only `Host() != ""` (`device.go:425-427`, with a FIXME asking for exactly this subnet check).
   The fix must ignore an address outside the daemon's own subnets.

### 4.4 Secrets and configuration

- Only the daemon reads `myhome.yaml` and `MYHOME_*` variables through Viper
  (`myhome/daemon/run.go:135-136`, key replacer `.` to `_`). `ctl` reads neither.
- Secrets live in `/var/lib/myhome/.env` (`linux/systemd/myhome.service:37`), owner-edited. The
  existing pattern is one getter per secret, never a flag (`run.go:363-428`).

Consequence: **if the passwords live in the daemon's secrets file, the daemon must perform every
Wi-Fi write that needs one.** The CLI sends labels, never passwords.

### 4.5 Device resolution

- `model.Router` (`internal/myhome/model/router.go:23-34`) must only return directly dialable
  addresses; relaying is #336.
- The SFR router resolves by MAC from the box's table (`internal/myhome/sfr/router.go:123`). A client
  behind a Shelly AP is not in that table; the parent is. mDNS (`pkg/shelly/mdns.go`) does not cross
  the NAT. So a client behind a Shelly AP has no host and is reached over MQTT only, once it is on
  the broker.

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

No password. The name is re-read on each check (section 7) because firmware can change it
(changelog 2.2.1).

### 5.4 Nothing else is stored

Scan results and plans are not persisted, apart from the before-state backup files
(section 6.4). Which AP a device is on over time is #707's job.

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
  C -->|yes| C1[sta = best Shelly AP<br/>sta1 = see open point O1]
  C -->|no| N[Change nothing, report]
  A --> R[roam.rssi_thr = weaker of sta, sta1 minus margin<br/>clamped to -90..-70]
  B1 --> R
  B2 --> R
  C1 --> R
```

Details the decisions leave open, settled here:

- **"Best other main AP, even weak"**: the strongest by median, which may be -100 (not seen).
  `sta1` can name a network the device cannot currently see: the write is allowed.
- **Roaming threshold**: computed from the chosen networks that were actually seen (median above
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

- **Passwords travel only over HTTP from the daemon to the device**, never over MQTT. A
  `WiFi.SetConfig` on the broker would hand the password to every subscriber. A device with no
  HTTP path (no address, no `mport`) is reported, not written.
- **One working network stays configured until the new one is confirmed.** The network the device
  is on now (`C`, read from `WiFi.GetStatus.ssid`) is kept as `sta1` until the device is confirmed
  on the planned primary `P`.
- **Precondition**: `C` must be a network whose password the daemon holds (a main AP or a Shelly
  AP). Otherwise the daemon cannot rebuild it after a failure, so it refuses and reports.
- **Before-state first**: `WiFi.GetConfig`, `WiFi.GetStatus` and `Shelly.GetDeviceInfo` are saved
  to `/var/lib/myhome/wifi-backup/<device-id>-<unix-ts>.json` (mode 0600) before any write. The
  config contains no passwords, since the firmware does not return them.
- The device is reached for verification by whatever path works after the reconnect: HTTP at its
  re-resolved address, or MQTT. The read (`WiFi.GetStatus`) carries no secret, so MQTT is
  acceptable for it.

### 7.2 Sequence

```mermaid
sequenceDiagram
  participant CLI as ctl
  participant D as daemon
  participant Dev as device
  CLI->>D: wifi.plan(device)
  D->>Dev: WiFi.GetStatus, WiFi.GetConfig, 3x WiFi.Scan (HTTP)
  D-->>CLI: plan (labels, medians, roam), no secrets
  CLI->>D: wifi.apply(device, plan hash)
  D->>D: save before-state
  D->>Dev: Stage 1 WiFi.SetConfig sta=P, sta1=C (or B if C=P), roam
  Note over Dev: reconnects about 1 s later
  D->>Dev: poll WiFi.GetStatus until confirm_timeout
  alt on P, got ip, rssi at or above min_rssi - 5
    D->>Dev: Stage 2 (only if C differs from P and B) sta1=B
    D->>Dev: verify still on P
    D->>Dev: Stage 3 AP handling (section 8.8)
    D-->>CLI: applied
  else on C (P failed)
    D->>Dev: rollback sta=C, sta1=before-state sta1 if known else disabled
    D-->>CLI: rolled back, reason
  else unreachable after strand_timeout
    D-->>CLI: STRANDED, recovery steps
  end
```

`wifi.apply` carries a hash of the plan the owner confirmed. The daemon recomputes the plan from a
fresh scan and refuses if the hash differs, so what is written is what was shown.

### 7.3 Confirmation

Confirmed means: `status` is `got ip`, `ssid` is the planned primary's, and the signal is no more
than 5 dB under `min_rssi` (the reading moves). The device must still be there after a 60 s
stability window. `confirm_timeout` (default 90 s) is a placeholder until E2 measures how long a
reconnect and a fallback actually take.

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

- the design writes `roam.rssi_thr` and `roam.interval` as decided, because the values are harmless
  whatever roaming does;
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

| Function | Today, for a client behind a Shelly AP | Needed |
|---|---|---|
| Setup over HTTP | No host (section 4.5); MQTT only, and only once the device is on the broker. A new client is on no broker. | Reach it at `<parent ip>:<mport>` from the parent's `WiFi.ListAPClients`, matched by MAC (E4). |
| Wi-Fi writes (passwords) | Not possible without HTTP (rule 7.1). | Same `mport` path. |
| Reboot wait (`setup.go:427-471`) | Works over MQTT. Over `mport`, the mapping may change after the client reconnects. | Re-read `ListAPClients` after the reboot (E4 measures stability). |
| Firmware update | Documented: the extender gives internet access. | Nothing. |
| MQTT | Works if the broker address is an IP (section 4.1). | Keep writing an IP. |
| Script UDP debug | Outbound UDP through NAT should work. | E4 checks. |
| Daemon resolution | mDNS and the SFR table miss the client. | `mport` resolution on demand. |
| Reconcile loop | Skipped: no host (`manager.go:810`). | Accept as a degraded mode, or use `mport`. |
| Defect 7 | After fixing defect 1, a `192.168.33.x` host would make HTTP time out on every call. | Ignore off-subnet addresses. |

How much of #336 is needed: **only the `mport` path, resolved on demand** (at setup, at `wifi
check`, on a `ctl` command), by calling `WiFi.ListAPClients` on marked Shelly APs. That is an
explicit user action, not polling (Rule 3). The `HTTP.GET` relay and the polling `Router` that #336
proposes are not needed for setup. This needs defect 6 fixed (a device holds `host:port`) and E4
to pass. If E4 fails, Shelly AP fallback is limited to clients already on the broker, and Wi-Fi
writes to them are impossible under rule 7.1: phase 7 would then stop at reporting.

### 8.4 Losing a parent

- A client keeps running its local automations (scripts, input to output) without Wi-Fi.
  Broker-dependent flows pause (Rule 2).
- When the parent is off or rebooting, the client cannot connect to `sta` and falls back to `sta1`
  [DOC]. Whether it comes back when the parent returns is E1's question.
- Parents reboot on firmware updates, at a random time between 03:00 and 05:00
  (`setup.go:625-692`). A client may then sit on its backup until it returns (E1).
- A moved parent changes the client's signal. The check command re-plans.
- Client limit: 5 per Shelly AP [KB], not measured. The planner never assigns a client to a parent
  at or above `shelly_ap_max_clients`. E5 measures the real limit if spare devices allow.
- One hop: the planner only accepts a parent whose last pushed `wifi.ssid` is a main AP. A parent
  that itself fell back to a Shelly AP stops being a candidate. Existing clients are not moved
  automatically. The check command reports them.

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
  planner then treats them as not seen (open point O4).
- Disturbance and cost: E3, on the smallest target. Scans are done one device at a time, never on
  several devices at once.

### 8.8 The device's own AP when the device is not a Shelly AP

A factory device broadcasts an open AP [DOC example: `"is_open": true, "enable": true`]. An open
AP on a device on the house network is an unauthenticated way in. A secured one on every device
adds beacons on the house channel. Setup's stage 3 therefore **disables the AP and the range
extender** on a device with `wifi_ap = 0`, after the Wi-Fi is confirmed (needs defect 4 fixed).
The cost: a device stranded later can only be recovered by a factory reset. The alternative is in
open point O2.

`--ap-passwd` disappears. A device becomes a Shelly AP only through `ctl shelly wifi ap enable
<device>` (section 8.9).

### 8.9 Commands

- `ctl shelly setup <device>`: core setup as today (`SetupDevice`), then, if a daemon answers,
  `wifi.plan` and `wifi.apply` without asking for a **new** device (setup is the confirmation).
  The Wi-Fi flags go away. With no daemon, the Wi-Fi step is skipped with a message.
- `ctl shelly wifi check [<pattern>]`: for each matched device, one at a time, prints current
  `sta`/`sta1`/roaming by label, the connected network, the medians, the plan and the differences
  ("on backup", "primary drift", "roaming drift", "AP open", "behind a Shelly AP that is no longer
  on a main AP"). With `--apply`, asks for confirmation for each device before `wifi.apply`.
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
Passwords never appear: the plan and outcome types hold labels, and the Wi-Fi config type gets a
log-safe formatter with a test.

### 8.10 New devices still on their factory AP (later)

The decided starting state is a device already on the home Wi-Fi (owner's app or web UI, as
today). A device still on its factory AP needs a machine joined to that AP, which cannot reach the
daemon holding the passwords. This stays out of the phases below (open point O3).

## 9. Experiments

None of these has been run. Network configuration is **not** a standing authorization
(`.claude/skills/shelly/references/field-discipline.md`, "Not authorized"): the owner must name the
test devices and hours before any of them runs. Results go into this document and #978 as they are
obtained.

Common rules: one experiment per device at a time; a non-critical, mains-powered Gen2+ device on a
bench or in a room where losing it costs nothing (never the pool pump, the gate devices or a heater
in service); the test device keeps its own AP enabled **with a password** during the experiment as a
recovery path; capture before-state first.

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

- **Device**: the smallest-RAM device class installed (for example a Mini Gen3), non-critical.
  Reboot first (`mem_peak` is a device-wide high-water mark).
- **Steps**: 3 scans 5 s apart over HTTP. Record each call's duration, `ram_free` before and after,
  the result count, duplicate names, whether T's own network appears, whether the broker connection
  drops (`<id>/online`, events). Then repeat on a Shelly AP with a client connected, and watch the
  client.
- **Expected**: nothing documented.
- **Decides**: `scan_spacing`, the RPC timeout for scans, and whether scanning a Shelly AP is safe
  for its clients.

### E4. Reaching a client behind a Shelly AP

- **Devices**: T as a client of X.
- **Steps**: `WiFi.ListAPClients` on X; `http://<X ip>:<mport>/rpc/Shelly.GetDeviceInfo` from the
  NAS's network; T on the broker; reboot T, then X, and re-read `mport` each time;
  `Shelly.CheckForUpdate` on T; UDP debug from T to a workstation (then turn debug off, as the
  project rules require).
- **Expected**: HTTP through `mport` [DOC + FIELD]; the rest unknown.
- **Decides**: phase 7 (Shelly AP fallback) goes ahead or stops at reporting.

### E5. Client limit (optional)

- **Devices**: X and as many spare devices as available, up to 6.
- **Steps**: connect them one by one; record `ap_client_count`, and whether the sixth is refused.
- **Expected**: 5 [KB].

### E6. Factory AP behaviour

- **Device**: T.
- **Steps**: with T on the indoor AP, read whether its AP is still up. Disable the AP; power X off
  with T on X and no `sta1`; check whether T's AP comes back.
- **Decides**: open point O2 (keep or disable the AP), and the recovery text in 7.4.

E0 (owner, no device): confirm that both main APs bridge onto the home LAN (same subnet and DHCP
server), so a device keeps a reachable address when it moves between them.

## 10. Where this design adds to the decisions

None of the owner's decisions is unworkable. These details were not covered, or the code forces a
choice:

1. **Wi-Fi writes run in the daemon**, because only the daemon reads the secrets file (4.4). The
   CLI only sends labels.
2. **Passwords go over HTTP only**, never MQTT (7.1). Today's `device.setup` RPC carries them over
   the broker.
3. **The scan hides networks at or below about -85 dBm** (changelog 1.5.0). "Another main AP even
   if weak" may therefore be a network the scan cannot see. The design writes it anyway.
4. **The one-hop rule is stricter than the firmware**, which supports chains since 2.0.0. Both ends
   need firmware 2.0.0 or later.
5. **Auto-setup does not touch Wi-Fi** (8.5).
6. **Stage 3 disables the AP on devices that are not Shelly APs** (8.8; O2 is the alternative).

## 11. Phases

Each phase is implemented and tested on its own. Experiments run alongside, on the owner's
authorization.

| Phase | Content | Tests | Gate |
|---|---|---|---|
| 0 | Fix `pkg/shelly/wifi` types (defects 1, 3, 4, 5), `Device.Ip()` (defect 2), ignore off-subnet hosts (defect 7). | Unit tests decoding the documented JSON; `UpdateHost` subnet guard. | None. Side instance check before release, since it changes host learning fleet-wide. |
| 1 | Config and secrets (5.1, 5.2); remove Wi-Fi flags from `setup`, `--password` from `wifi config`, the password fields from `DeviceSetupParams`; auto-setup Wi-Fi-free. | Config parsing with test values; RPC types carry no password field. | None. |
| 2 | Pure selection (section 6) in `internal/myhome/wifi`. | Table tests: each branch of 6.3, ties, absent networks, clamps. | None. |
| 3 | `wifi.plan` and `wifi.apply` RPC with the staged apply (section 7), main APs only; `setup` calls them. | Fake device for the stage machine (confirm, rollback, strand); one live run on the test device. | E2 for timeouts. |
| 4 | `ctl shelly wifi check [--apply]`. | Fake fleet; live read-only run. | Phase 3. |
| 5 | Devices table columns; `ctl shelly wifi ap enable/disable`; stage 3 AP handling. | Migration test; guard tests (excluded, battery, not on main AP). | E6 for the AP choice. |
| 6 | Defect 6 (`host:port`), on-demand `mport` resolution. | Unit tests; live E4 setup. | E4. |
| 7 | Shelly APs in selection and apply. | Table tests for Shelly AP branches; live run with a test client. | E1, E4, phase 5, phase 6. |

Phase 8, factory-AP devices, is deferred (8.10).

## 12. Open points for the owner

- **O1. Backup when no main AP qualifies and a Shelly AP is primary.** Recommendation: the
  strongest main AP even if weak, because it does not depend on a second Shelly device. A second
  Shelly AP is the alternative.
- **O2. Device AP on devices that are not Shelly APs.** Recommendation: disable it (8.8) and accept
  factory reset as the recovery. The alternative is to keep it on, secured with the house Shelly AP
  password, as a recovery path, at the cost of beacons from every device.
- **O3. Factory-AP devices.** Recommendation: keep the current manual first step (owner's app or
  web UI puts the device on the home Wi-Fi), then `setup`. Revisit only if that step becomes a
  burden.
- **O4. Hidden networks.** If either main AP hides its name, the scan cannot see it and selection
  fails. Recommendation: confirm both broadcast their name (owner check, as E0).
- **O5. Authorization for the experiments.** Name the test device(s), the spare devices for X and Y,
  and the hours.
