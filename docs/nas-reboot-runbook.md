# NAS reboot runbook

> Last verified: 2026-12-01, after a planned reboot of the NAS (`gruissan.local`, 192.168.1.2).

The NAS runs the `myhome` daemon, the MQTT broker (`tcp://192.168.1.2:1883`) and the nightly
`myhome-update.timer`. A reboot interrupts all three. This runbook says what to do before the reboot,
what to check after it, and which post-reboot states need a decision rather than an automatic fix.

Everything here is read-only except the snapshot step. Do not change units, drop-ins or timers
while checking.

## Before the reboot

1. **Snapshot `events.db`.** Retention is 90 days and the daemon purges older rows hourly, with no
   archive. Anything you may want later must be copied before the reboot. Use the SQLite backup API
   so the copy is consistent while the daemon is writing:

   ```bash
   python3 -I - <<'PY'
   import os, sqlite3, time
   src = sqlite3.connect("file:/var/lib/myhome/events.db?mode=ro", uri=True)
   dst_path = os.path.expanduser(f"~/events-{time.strftime('%Y%m%d-%H%M')}.db")
   dst = sqlite3.connect(dst_path)
   src.backup(dst)
   dst.close(); src.close()
   print(dst_path)
   PY
   ```

   `sqlite3` is not installed on the NAS; the Python module is.

2. **Avoid the nightly update window.** `myhome-update.timer` runs at 04:30 and installs whatever
   `releases/latest` resolves to. Do not reboot during that window, and do not reboot while a
   hand-installed or draft build is on the NAS unless the timer is masked (see below).

3. **Note the current state** so the post-reboot check has something to compare against:

   ```bash
   systemctl show myhome.service -p Result -p ExecMainStatus -p RuntimeMaxUSec
   systemctl is-enabled myhome-update.timer myhome-db-backup.timer
   ls /etc/systemd/system/myhome.service.d/ 2>/dev/null
   myhome version   # /usr/bin/myhome
   ```

## After the reboot

Expect the following. None of it is a fault by itself.

- `myhome.service` restarts and re-announces roughly 41 `device.online` events. This is the normal
  rediscovery burst.
- The journal is `Storage=volatile`, so `journalctl -b` may be empty or short right after boot.
  Use `events.db` for anything that needs to survive a rotation.

Then check, in this order:

| Check | Command | Expected |
|---|---|---|
| Daemon | `systemctl show myhome.service -p Result -p ExecMainStatus -p ActiveEnterTimestamp` | `Result=success`, `ExecMainStatus=0`, timestamp after the boot |
| Broker | `ss -ltn \| grep ':1883'` | a listener on `*:1883` |
| Web UI | `ss -ltn \| grep ':80 '` | a listener on `*:80` |
| Runtime cap | `systemctl show myhome.service -p RuntimeMaxUSec` | `2d`, unless the #695 drop-in is in place (see below) |
| Timers | `systemctl is-enabled myhome-update.timer myhome-db-backup.timer` | see "Decisions" below |
| Binary | `/usr/bin/myhome version` | the latest published release, or the build you deliberately installed |

The broker is not `mosquitto.service`. Identify the unit that serves port 1883 before relying on
its name in a script (`ss -ltnp | grep ':1883'`).

## Decisions after a reboot

These states are legitimate in some situations and wrong in others. Decide, then record the decision
in the handover issue for the work in progress.

- **`myhome-update.timer` masked.** Masking keeps the nightly install from overwriting a hand-picked
  build. Re-enable it once that build is the published latest:
  `systemctl unmask myhome-update.timer && systemctl enable --now myhome-update.timer`.
  A timer left masked by accident means the NAS silently stops receiving releases.
- **`myhome.service.d/no-runtime-max.conf` absent.** The packaged `RuntimeMaxSec=172800` (2 days)
  applies. That is the intended steady state once the 2-day goroutine watch of #695 has passed. Until
  then, the drop-in (`RuntimeMaxSec=infinity`) may still be wanted. Whichever you choose, run
  `systemctl daemon-reload` after any change to a drop-in.
- **A restart count that keeps climbing** is expected at the 2-day cadence. Check
  `ExecMainStatus` and `Result` before calling it a crash loop.

## Packages and postinst

If the reboot is combined with a `dpkg -i` of a new `.deb`, the postinst does more than swap the
binary: it pushes packaged scripts to every device whose `script/<name>` KVS marker differs, and
re-enables both timers. Read the operational notes in `CLAUDE.md` ("NAS operational facts") before
installing, and do not install a draft release by copying files by hand.

## Records

- Put the snapshot path and the post-reboot results in the handover issue, not in chat.
- Post-reboot journal evidence does not survive. Keep the values you need in the issue.
