# #917 Record occupancy changes and vacuum missions, bin and stuck events in events.db

> Last updated: 2026-12-02. Phases 1-4 done (make test green, 243 s); phase 5 done; phase 6 (live test) in progress, see #917 comments.

## Goal

Phase one of the vacuum agenda (#839 §3.9, handover #925): write what happens to `events.db`
with **no behaviour change**, so that 1 to 2 weeks of data can set the scheduler's delay, the
per-room duration thresholds and the alert thresholds. See #917 for the event table.

## Current state (origin/main 4f0d0167)

- `myhome/vacuum` records only `vacuum.clean_requested` (#860) through `vacuum.EventRecorder`,
  adapted in `myhome/daemon/vacuum_events.go`. `onStatus` logs phase/error/bin_full changes only.
- `myhome/occupancy` publishes retained `myhome/occupancy` on every input change and every phone
  sighting, and `occupied:false` when the 12 h window expires. Nothing is recorded.
- Only the robot owner has a robot connection (`onStatus` runs on the owner); the follower
  (#783, PR #796) is not merged, so no duplicate writers today.

## Phases

1. ✅ Plan.
2. ✅ Vacuum: `myhome/vacuum/mission.go`, a pure tracker fed every state push (`observe(prev, cur)`),
   returning the events to record; `onStatus` records them outside the lock. Commands sent by the
   daemon (`vacuum.clean`, `vacuum.command start`, bridge commands) are noted so a mission that
   opens soon after is attributed to `myhome`. Done when tests cover: completed room clean,
   immediate abort (224), stuck, bin full then removed and reinserted, app-started mission.
3. ✅ Occupancy: `occupancy.changed` on transitions only (reason `input`, `mobile`, `timeout`; never
   a phone name or MAC), via an `EventRecorder` interface like the vacuum's. Done when tests show
   one event per transition and none for repeated sightings.
4. ✅ Daemon wiring: one adapter for both recorders. `make test` green.
5. ✅ Away signal and agenda dry run (owner, 2026-12-02, PR #927): `myhome/occupancy/away.go`
   publishes retained `myhome/occupancy/away` after `daemon.occupancy_away_after` (default 15 min)
   with no input change and no phone sighting, and records `occupancy.away_changed`; never away
   with no phone configured. `myhome/vacuum/agenda_dryrun.go` subscribes and records
   `vacuum.agenda_would_start` (with `ready` / `blocked_by`) on away, and `vacuum.agenda_back` on
   back, with `would_dock` true **only** for a mission the agenda started: a manual mission is
   never interrupted (owner). No command is ever sent. Room selection stays with #918.
6. Install the PR's package on the NAS (update timer disabled) and test live: injected away/back,
   a natural empty period, a UI and an app room clean, bin out and in.
   - 2026-12-02: `0.14.0-64-gf024d731` installed, `myhome-update.timer` **disabled** (re-enable on
     release). Injected away/back recorded correctly. Found and fixed: a phone with status
     `offline` counted as seen because the box's `alive` is non-zero for every host (`4bb0ac5b`).
   - Pending (owner): UI and app room cleans, bin out and in, injected away/back during a manual
     clean, a natural empty period.

## Mission boundaries (heuristic, data decides)

- **Opens** when no mission is open and either `cycle` leaves `none` (except `dock`/`evac`), or
  `nMssn` changes. The second case catches the immediate abort (error 224): the robot reports a
  new `nMssn` with an error while `cycle` stays `none` (see `aborted()` in `clean_test.go`).
- **Closes** when `cycle` is back to `none` (possibly in the same update).
- **Outcome**: `stuck` if phase `stuck` was seen; `aborted` if it ends with an error; `stopped`
  if the last active phase was `stop`, `hmUsrDock` or `hmMidMsn` (sent home mid-mission and never resumed, measured 2026-12-06), or it never reached `run`; else `done`.
  `interrupted` is reserved for the scheduler (#919).
- A mission already running at daemon start is joined: no `mission_started`, and its
  `mission_ended` carries `joined: true`.
- `mission_minutes` is the largest `mssnM` seen during the mission (it may reset at the end).

Raw fields (`cycle`, `phase`, robot `initiator`, `nMssn`) go into the event data so the
heuristic can be re-checked against real missions.

## Key files

- `myhome/vacuum/mission.go`, `mission_test.go` (new)
- `myhome/vacuum/service.go` (`onStatus`), `rpc.go` (`Command`), `clean.go`, `bridge.go`
- `myhome/occupancy/occupancy.go`, `occupancy_test.go`
- `myhome/daemon/vacuum_events.go`, `daemon.go`

## Known pitfalls

- `events` has `UNIQUE (device_id, component, event, ts)` with ts in seconds: two identical events
  in one second are dropped. Acceptable for these edges.
- The robot is named by its display name in events, never by its BLID (#860).
- Public repo: no phone names or MACs in event data, tests or docs.

## Verification query (NAS, after release)

```sql
SELECT datetime(ts,'unixepoch','localtime') t, event, data FROM events
WHERE event LIKE 'vacuum.%' OR event = 'occupancy.changed'
ORDER BY ts DESC LIMIT 50;
```

### 2026-12-03: vacuum bridge on by default

The owner asked to turn the MQTT bridge (#782) on and make it the default. On the NAS it is on through
`vacuum: {bridge: true}` in `/etc/myhome/myhome.yaml` (backup `myhome.yaml.bak-917-bridge`), daemon
restarted, `vacuum/<id>/state` published. In this PR `vacuum.bridge` now defaults to `true`
(`v.SetDefault` in `readVacuumConfig`); `MYHOME_VACUUM_BRIDGE=false` turns it off. Once this build is
the released one, the yaml line on the NAS is redundant and can be removed.

### 2026-12-03 08:13-08:31: live room clean (Salon, region 20), owner-approved

Started with `myhome ctl vacuum clean --room salon` on the NAS. Events: `clean_requested`, then
`mission_started` (initiator `myhome`, regions `["20"]`, robot initiator `localApp`); an injected
away gave `agenda_would_start` blocked by `mission_running`, `not_docked`; an injected back gave
`agenda_back` `would_dock: false`; the mission ended on its own as `done` after 18 min. Two robot
facts from the journal (779 state pushes): nMssn rose 1075 -> 1076 a few seconds after the cycle left
`none`, and mssnM stayed 0 in every push. Fix: the tracker keeps the latest nMssn, so
`mission_ended` carries the robot's number (`TestMissionNumberRaisedAfterStart`, fails without it).
`mission_minutes` is 0 for room cleans on this robot; use `wall_minutes`.

## 2026-12-05: rooms in `vacuum.mission_ended` (owner request, for #932)

`mission_ended` now carries `regions` and `map_id` when the mission was a room clean (the same
values as `mission_started`, captured when the mission opens). A whole-home clean, or a mission whose
start echo is stale, carries neither. The robot does not report which rooms it finished, so the
last-cleaned rule in #932 credits the regions only on outcome `done`. Tests:
`TestMissionRoomCleanCompletes` (fails without the change), `TestMissionStartedFromTheApp`
(whole-home end names no regions).

## 2026-12-06: owner tests on the NAS (button, bin, room clean without cloud)

- Bin out at 18:21:23, back in at 18:21:43: `bin_removed` / `bin_inserted` recorded.
- CLEAN button: a short press on a sleeping robot only wakes it; a second short press starts a
  mission (`initiator: manual`). A long press sends the robot to sleep (`last_command: sleep`).
- The owner did not stop the mission: they picked the robot up and put it on the dock by hand.
  It then kept the mission open (`cycle: clean`, phase `charge`) for over 3 minutes, until `vacuum stop`. Its last
  active phase was `hmMidMsn`, and the outcome came out `done`. Fixed: `hmMidMsn` as the last
  phase now gives `stopped` (`TestMissionSentHomeMidMissionIsStopped`, fails without the fix).
  For the scheduler (#919): a mission paused on the dock looks "running" indefinitely.
- Room clean of rooms 8 and 18 with the iRobot cloud hosts blocked on the NAS (#930 S3): room
  sync failed at start and the stored rooms were kept; the robot accepted the stored map version.

## 2026-12-08: switch events record their `source` (for #916)

The owner counts a light switched on by a person (wall input or web command) as presence. Switch
events in `events.db` now carry the device-reported `source` (what triggered the output change), so
a week of real values can show which ones mean "a person" before occupancy uses them. The owner has
no indoor motion sensor: the BLU motion sensors are outdoors and must not count as presence.
