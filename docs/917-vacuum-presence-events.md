# #917 Record occupancy changes and vacuum missions, bin and stuck events in events.db

> Last updated: 2026-12-02. All phases done; full make test green in 243 s (2026-12-02).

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

## Mission boundaries (heuristic, data decides)

- **Opens** when no mission is open and either `cycle` leaves `none` (except `dock`/`evac`), or
  `nMssn` changes. The second case catches the immediate abort (error 224): the robot reports a
  new `nMssn` with an error while `cycle` stays `none` (see `aborted()` in `clean_test.go`).
- **Closes** when `cycle` is back to `none` (possibly in the same update).
- **Outcome**: `stuck` if phase `stuck` was seen; `aborted` if it ends with an error; `stopped`
  if the last active phase was `stop` or `hmUsrDock`, or it never reached `run`; else `done`.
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
