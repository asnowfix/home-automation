# #909 crash capture (option 1 only)

> Last updated: 2026-11-29

## Goal
An unrecovered panic or fatal runtime error (`fatal error: concurrent map writes`) in
`myhome daemon run` leaves the all-goroutine traceback in a file that survives journal rotation
and reboot. Out of scope: hangs (#910), core dumps, SIGKILL, OOM-killer, power loss before the
page cache is flushed.

## Design
- `debug.SetCrashOutput` (Go 1.23+) on a file opened at startup; installed only from the `daemon run`
  RunE (`myhome/daemon/run.go`), never from `ctl`.
- `GOTRACEBACK=all` in `linux/systemd/myhome.service`: all goroutines, no core dump (`crash` would
  add SIGABRT + core dump).
- Location: plain relative `crashes/` dir (cwd is `/var/lib/myhome`), like `myhome.db`; no new option.
  Daemon creates it itself (MkdirAll, 0700) so no postinst change.
- Retention: at startup a non-empty `crashes/crash.log` is renamed `crash-<UTC ts>.log`; keep the
  newest 5 rotated files.
- Backup: `myhome-db-backup.sh` only exports devices JSON to `backups/`, so crash files are excluded.
- Logic lives in new `myhome/daemon/crash.go`; edits to shared files are one call in run.go and one
  line in the unit (keeps #841 rebases clean).

## Phases
1. Plan - DONE
2. crash.go + tests (re-exec panic, fatal, retention)
3. Wire run.go + unit; local daemon crash evidence (build-tagged trigger, not in release)
4. make test
