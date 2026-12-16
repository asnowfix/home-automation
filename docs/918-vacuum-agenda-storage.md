# 918: vacuum agenda storage, vacuum.agenda.* RPC and CLI

> Last updated: 2026-12-12 (phases 1-4 done; phase 5, full make test, running)

Issue #918, child of the vacuum agenda campaign #839 (epic #606). Out of scope: the
scheduler (#919), the manual "I'm leaving" trigger (#959), the panel (#920), map geometry
and the per-region `last_cleaned` of #932.

## Goal

Persist the agenda and expose it over RPC and `myhome ctl vacuum agenda ...`, shaped so that
the scheduler (#919, which takes a trigger input) can ask "which rooms next" and record
"room cleaned at T" or "mission interrupted".

## Owner decisions (2026-12-01) that drive the design

- Q6: no rotation pointer. Each room has a persisted **last successful clean** time. The next
  rotation room is the one cleaned longest ago (never cleaned counts as oldest); ties break on
  the stored order.
- Only a mission that completed (`done`, #917) updates it. Abort, stuck, stopped, interrupted
  (someone came home), closed door (#923) or incomplete mission never do.
- Q1: a session is the kitchen (cadence `daily`, if not cleaned today) + the next 2
  rotation rooms. `vacuum.agenda.get` returns the next session's rooms first, then the rest.

## Design

### Storage (`myhome/vacuum/agenda_storage.go`, in myhome.db next to `vacuum_regions`)

Created with `CREATE TABLE IF NOT EXISTS` in `NewStorage`; columns added later go through the
COUNT(*) pragma_table_info pattern of AGENTS.md "Database Patterns".

| table | columns |
|---|---|
| `vacuum_agenda_rooms` | `blid, room_id, position, cadence (daily/rotation), skipped_until, last_cleaned_at, last_attempt_at, last_attempt_outcome`; PK (blid, room_id) |
| `vacuum_agenda_settings` | `blid` PK, `enabled` (default 0: automation is off until the owner enables it) |
| `vacuum_agenda_runs` | `id, blid, room_id, ended_at, outcome, mission_minutes` (NULL when the mission cleaned several rooms); small own history so the median duration needs neither events.db nor its 90-day retention |

`set` keeps the history of rooms that stay in the list.

### Selection (pure function, `agenda.go`)

1. A room is unusable, with a reason, when: `no_area` (no region assigned to it, #751),
   `stale_area` (all its areas stale), `skipped` (`skipped_until` in the future).
   Outside rooms (#770) have no flag yet: they are skipped by not being in the agenda
   (open question below).
2. Usable `daily` rooms not cleaned today (local date of `now`) come first, in stored order.
3. Usable `rotation` rooms by last successful clean ascending (never = oldest), ties by order.
4. Session = the daily rooms due + the first 2 rotation rooms. Output order: session, then
   remaining rotation rooms in the same order, then daily rooms already done today, then
   unusable rooms with their reason.

### Scheduler-facing Go API (not RPC; the scheduler lives in the same service)

- `Service.AgendaPlan(now) (*myhome.VacuumAgendaResult)`: what `get` returns; the scheduler
  takes `Session` rooms from it.
- `Service.AgendaCleaned(room, at, minutes)`: room cleaned successfully at T.
- `Service.AgendaAttempted(room, at, outcome)`: mission not completed ("interrupted",
  "aborted", ...): records the attempt only, never the last clean.
- Automatic credit: when the mission tracker closes a mission with outcome `done`
  (`recordTracked`), every agenda room whose usable areas are all among the mission's
  regions is credited (a whole-home clean credits every agenda room). Manual and app missions
  count too: the room really was cleaned.

### RPC (CLAUDE.md "RPC System", four steps)

Verbs `vacuum.agenda.get|set|skip|enable`; types in `internal/myhome/vacuum_agenda.go`;
signatures in `methods.go` (and `methods_test.go`); handlers in `myhome/vacuum/rpc.go`.

### CLI (`myhome/ctl/vacuum/agenda.go`, relays the RPC only)

`vacuum agenda [show]`, `agenda set <room>[:daily|rotation] ...`, `agenda skip <room> [--until T | --clear]`,
`agenda enable|disable`.

## Phases

1. Plan + types, verbs, signatures. DONE
2. Storage + selection + tests. DONE
3. Handlers + mission credit + tests. DONE
4. CLI + tests, docs/vacuum.md. DONE
5. Full `make test` in the background.

## Open questions for the owner

- Outside rooms (#770) have no flag in the data model today.
- (answered 2026-12: yes) The agenda tables are carried by `ctl db export/import`: rooms with last clean and attempt, settings and run history.
