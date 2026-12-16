# Day plan service (#946)

> Last updated: 2026-12-16. Phases 1-6 and 8 done on `feat/946-day-plan` (PR #954); phase 7 (NAS
> check) pending, coordinator/owner.

## Goal

Heating works on days, not minutes. The day plan gives the **day type of the house and of each
room, for today and the next 7 days** (8 days in all), computed in the daemon from, in priority
order:

1. an optional **house away calendar**: a day fully covered by one of its events is `away` for the
   house and every room;
2. **room booking calendars**: an all-day event in a room's calendar makes that room `home-office`
   that day; the rest of the house keeps the weekday type;
3. **weekday defaults**: the stored global weekday defaults (`temperature.setweekdaydefault`),
   falling back to `day-off` on Saturday/Sunday and `work-day` otherwise, exactly like
   `rooms.Service.getDayType`.

Part of epic #941 (step 8). Consumer: #947 (heaters on the day plan), blocked by this.

## Current state (origin/main a442d882)

- Day types `work-day` / `day-off` in `internal/myhome/temperature.go`.
- `myhome/rooms/temperature.go` has an unwired `externalDayTypeAPI` placeholder.
- `myhome/ical` fetches each room's `ical_url` (stored in the rooms DB table) once a day and
  publishes **today's** timed busy slots on `myhome/rooms/<id>/agenda` (retained), read by
  `heater-controller.js` gate 4. Its fetch uses `http.Get` with no timeout.

## Design decisions

| Decision | Choice | Why |
|---|---|---|
| Where | new module `myhome/dayplan` (pure `Compute` + `Service`), iCal day parsing added to `myhome/ical` | keeps the agenda code path untouched; `Compute` is a pure, table-tested function |
| Topic | `myhome/dayplan`, retained, JSON | one document for the house and all rooms; mirrors `myhome/attendance` |
| RPC | `dayplan.get`, no params, returns the same document | four RPC steps; verb and signature in separate blocks (`const.go` own block, `methods.go` own `init()`), types in `internal/myhome/dayplan.go` |
| Room calendar URL | the existing per-room `ical_url` (rooms DB) | it already is the room's booking calendar; no second URL per room |
| Away calendar URL | `dayplan.away_ical_url`, env `MYHOME_DAYPLAN_AWAY_ICAL_URL`, **never a flag**, belongs in `.env` | it is a secret (private calendar address) |
| Other options | `dayplan.refresh` (default `1h`), `dayplan.fetch_timeout` (default `30s`), env only like attendance | refresh also rolls the plan over at midnight |
| Room bookings | only **whole-day** events (`VALUE=DATE`, or timed events covering the whole day). A timed booking (e.g. 09:00-17:00) does **not** make a room `home-office` | owner decision (PR #954): rooms are booked by the day; timed events stay agenda slots |
| Away days | a day is away only when an event covers it **entirely** | owner decision (PR #954): departure and return days keep their weekday type |
| Multi-day | all-day `DTEND` is exclusive (RFC 5545); missing `DTEND` = one day | standard |
| Cancelled | `STATUS:CANCELLED` events are ignored | cheap and avoids a false away |
| Internet-optional | `http.Client{Timeout}`; per source, the last good parsed dates are kept in memory **and** in SQLite (`dayplan_calendar_cache`), so they survive the 2-day restart; a source never fetched falls back to weekday defaults | absolute dates stay valid after a failed fetch |
| Heater wiring | **not** done here: `externalDayTypeAPI` stays unwired | no kind schedules exist yet for `away` / `home-office`; #947 wires the heaters |

### Day type names (agreed with the owner, PR #954)

`away` (house and every room) and `home-office` (booked room), alongside `work-day` and `day-off`.
All four are defined in `internal/myhome/temperature.go` (`myhome.DayTypes`, `DayType.Valid()`), and
every validation accepts them: the `temperature.setweekdaydefault` and `temperature.setkindschedule`
RPC handlers (`myhome/rooms/methods.go`) and the `ctl temperature weekday set` / `kind set`
commands. The topic `myhome/dayplan` is agreed too.

### Known limitations

- No `RRULE` expansion: a recurring weekly booking is seen only on its first occurrence. Follow-up:
  #966.
- `TZID` parameters are read as the daemon's local zone (same as the agenda parser).
- Folded (continuation) lines are unfolded only for the properties we read.

## Phases

1. Plan file. ✅ DONE
2. `myhome/ical`: `CoveredDays` (all-day, multi-day, timed whole-day, cancelled) + `FetchCoveredDays`
   with timeout; fixtures under `myhome/ical/testdata/`. Agenda code unchanged. ✅ DONE
3. `internal/myhome/dayplan.go`: types, verb block, signature `init()`. ✅ DONE
4. `myhome/dayplan`: `Compute` (pure) + `Service` (fetch, cache, publish, RPC). Tests: all-day
   booking, multi-day away, overlap, fetch failure keeps last plan, never-fetched falls back. ✅ DONE
5. Config (four-file rule, own `readDayPlanConfig` in `myhome/daemon/dayplan.go`) and daemon
   wiring next to the iCal agenda fetcher. ✅ DONE
6. `make test` (background) and report. See #946 comments.
7. NAS check (coordinator/owner): one booked home-office day and one test away event in the
   published plan. Not done by the implementing agent (no NAS action allowed).
8. Owner answers (PR #954): `away` / `home-office` accepted by every day-type validation, with
   tests; whole-day bookings only; partial away days keep their weekday type; RRULE in #966. ✅ DONE

## Key files

- `myhome/ical/days.go`, `myhome/ical/days_test.go`, `myhome/ical/testdata/*.ics`
- `myhome/dayplan/{plan.go,service.go,*_test.go}`
- `internal/myhome/dayplan.go`, `internal/myhome/temperature.go` (day types), `internal/myhome/const.go`, `internal/myhome/methods.go`
- `myhome/daemon/dayplan.go` (config + wiring), `myhome/daemon/run.go`, `myhome/daemon/daemon.go`
- `myhome/ctl/options/options.go`, `docs/configuration.md`, `myhome-example.yaml`
