# Design: follow-list reload on `kvs_rev`, and a bounded startup (#984, #985, settles #276)

Status: proposal, 2026-12-24. Not implemented. Written against branch `fix/984-985-blu-kvs-reload`
(based on `origin/main` `55c6e53b`).

**Architecture reference.** `docs/architecture/ARCHITECTURE.md` exists but was written on 2026-11-04
at `ccc92232`, about seven weeks before this branch. The few facts used from it (who consumes
`shelly-blu/events/+`, the daemon relying on retained replay to fill BLU sensor values) were re-checked
in the code. Nothing here depends on parts that could be stale, but a `principal-documenter` refresh
is due.

**Verified vs. inferred.** "Verified" means read in the code on this branch, or measured on a device
as reported in the brief (with the device named). Anything else is marked *(inferred)*.

## 1. The ask

Make the three follow-style device scripts (`blu-listener.js`, `blu-publisher.js`,
`status-listener.js`) pick up follow entries added, changed or removed in KVS without a script
restart (#984). Also make `blu-listener.js` start quickly, with bounded heap, whatever the number of
BLU sensors in the house, and stop retained messages from switching lights on at startup (#985).
Both changes touch the same reload path, so they are designed together. The doc also states which
reload guard each script should have, so #276 can be decided.

## 2. Context and evidence

### 2.1 How the three scripts load and reload today (verified in code)

All three keep a follow map in memory (`STATE.follows`), filled from KVS keys with one prefix each:

| script | KVS prefix | listens to | reload trigger today |
|---|---|---|---|
| `blu-listener.js` | `follow/shelly-blu/` | MQTT `shelly-blu/events/#` + local `shelly-blu` events | event handler, `info.event === "kvs"` |
| `blu-publisher.js` | `publish/shelly-blu/` | BLE scanner (publishes, does not subscribe) | same |
| `status-listener.js` | `follow/status/` | MQTT `+/events/rpc` | same |

The loader is the same in all three: `KVS.List {prefix: ...}`, then one `KVS.Get` per listed key,
building a **new** map that is installed at the end (`setFollows(newMap)`). `blu-listener.js` steps
through the keys with `queueTask` (one task every 200 ms) and also sets `STATE.reloading = true` for
the whole chain. While that flag is set, `handleBluEvent` re-queues itself through `queueTask`
**before** parsing the message, so it cannot know whether the MAC is followed. The other two scripts
have no guard. #276 proposes adding one.

### 2.2 Why #984 happens (measured on `development`, Plus1, firmware 1.7.5, 2026-12-24)

A probe script with one event handler and one status handler saw **no** event-handler event for
any KVS write: new key, changed value, delete, identical value, or a delete issued from inside the
script. Each write produced exactly **one** status-handler notification,
`{component: "sys", delta: {kvs_rev: N}}`, with N going up by one per write. The delta names no key
and no action. So the `"kvs"` branch in all three scripts is dead code on 1.7.5, and the only signal
is "some KVS key on this device changed". The owner saw the bug on a Shelly 1 Mini Gen3 with firmware
2.2.2. Nobody has probed that firmware, so whether it emits `kvs_rev` the same way is **unknown**
(§15 Q1).

`heater.js` (line 1322) and `heater-controller.js` (line 425) already reload on
`status.component === "sys" && "kvs_rev" in status.delta`, without debouncing.

The existing test (`internal/shelly/scripts/blu/blu_listener_test.go`,
`TestBluListener_KVSReloadPicksUpNewFollow`) injects a hand-made `{"info":{"event":"kvs",...}}` event,
so it passes whatever the firmware does. The emulator's `Shelly.addStatusHandler`
(`pkg/shelly/script/run.go:217`) is a no-op placeholder, so no test can currently deliver a `kvs_rev`
notification.

### 2.3 Why #985 happens (verified in code; numbers from the owner, Gen3 2.2.2)

At init `blu-listener.js` calls `loadFollowsFromKVS()` (sets `reloading`) and right after that
`subscribeMqtt()` on `shelly-blu/events/#`. `blu-publisher.js` publishes every advertisement with
`retain=true` (line 631). Several devices run the publisher (`docs/blu-relay-coverage.md`), so the
broker keeps one retained message per BLU sensor in the house. These N retained messages arrive at
subscribe time, while `reloading` is true, and each one becomes a queued closure that holds its
topic and payload (a few hundred bytes with the `bthome` frame).

The re-queue then feeds itself. A re-queued event that reaches the head of the queue while
`reloading` is still true queues itself **again**. Each `KVS.Get` step is also queued, so it lands
behind the whole backlog. So each key costs a full pass over the N events (N × 200 ms), and each
pass appends N more closures. `processTaskQueue` only resets `TASK_QUEUE` when it is fully drained,
so the closures it has already run stay referenced until then. Heap therefore only comes back once
the queue is empty. The owner's figures (one follow entry; queue 53 / index 39 during the load,
70 / 59 after it, `mem_free` 19138 → 8540 → 6790 → 19054) fit two passes over about 30 to 35
retained messages *(inferred; N was not counted)*.

The light switched on shortly after a restart with no new motion. The likely cause *(inferred, not
proven)* is that the followed sensor's retained message, carrying `motion: 1` from before the
restart, was processed as if it were live. The `MQTT.subscribe` callback gets `(topic, message,
userdata)` *(inferred from the Shelly docs and the existing `onMqttMessage(t, m, r)`)*, with no
retain flag. The payload has no timestamp: the publisher adds `rssi`, `address`, `bthome` and `relay`
to the decoded BTHome fields, and the BLU Motion BTHome frame is not known to carry `0x50` timestamp
*(inferred)*.

### 2.4 A second cost that the emulator hides (inferred, cheap to check)

The real `KVS.List` and `KVS.GetMany` parameter is `match` (a pattern with `*`). The Go client uses
it (`pkg/shelly/kvs/types.go`, `ListOrGetManyRequest.Match`) and the probe in the brief used it.
`prefix` is not a documented parameter *(inferred)*. The emulator's `kvs.list` honours `prefix`
(`run.go:879`), so the tests list only follow keys. If the firmware ignores `prefix`, the device
lists **every** key (script markers, `script/setup/done`, etc.) and runs one `KVS.Get`, and one pass
over the backlog, per key. The `"Skipping non-follow key"` branch in all three loaders suggests
someone saw that on a device. That would multiply #985's backlog by the total key count. §15 Q3.

### 2.5 Who consumes `shelly-blu/events/#` (verified)

- the daemon, `internal/myhome/shelly/blu/listener.go:175` (`shelly-blu/events/+`). It relies on
  retained replay to fill BLU sensor values at (re)connect (ARCHITECTURE.md, "Temperature / humidity
  / window");
- `heater.js` and `heater-controller.js`, per-MAC topics for door and temperature sensors, which also
  need the retained last value at start;
- `blu-listener.js`.

So the publisher's retain flag is a contract with the daemon and the heater scripts. This design
does not touch it.

### 2.6 `MQTT.unsubscribe` (verified use, unverified behaviour)

`heater.js` calls `MQTT.unsubscribe(topic)` (lines 792, 978) on devices in service, and the emulator
implements it. Nothing in the repo records whether it frees one of the 10 per-script subscription
slots, or what it returns, on 1.7.5 or 2.2.2. **Unknown.** This design does not rely on it (§9.3).

## 3. Goals and non-goals

### Goals

- G1. In all three scripts, a follow entry added, changed or removed in KVS takes effect without a
  script restart, triggered by the signal the device actually emits (`sys.kvs_rev`).
- G2. A `kvs_rev` caused by an unrelated KVS write (version markers, setup marker, pool runtime keys)
  costs at most one small RPC and never creates a backlog of deferred events.
- G3. With one follow entry, `blu-listener.js`'s startup load finishes in about one RPC round trip,
  whatever the number N of BLU sensors in the house. Its queue length and heap during startup do not
  grow with N.
- G4. A retained `shelly-blu/events/<mac>` message replayed at subscribe time does not switch
  anything on.
- G5. An event from a followed sensor that arrives while a reload is running is still handled (the
  reason the current guard exists), and is handled against a complete follow map, old or new.
- G6. Emulator tests deliver the reload signal as a device does (a status-handler `sys` delta with
  `kvs_rev`) and fail against today's scripts.

### Non-goals

- NG1. **A timestamp in the published BLU payload** so consumers could judge a retained message's age
  deterministically. That would be the cleaner answer to G4, but it changes a payload the daemon and
  the heater scripts consume and needs a heap measurement on every publisher (§9.5, §15 Q7).
- NG2. **Per-MAC MQTT subscriptions** in `blu-listener.js` (the direction #985 suggests). Built only
  if the measurement in §14 shows heap still grows with N after this change (§9.3).
- NG3. **Changing `blu-publisher.js`'s retain flag.** It would fix G4 for free and break the daemon's
  sensor cache and the heater scripts (§2.5).
- NG4. **Resynchronising `status-listener.js`'s "full" mirror after a missed event** (a startup
  `Switch.GetStatus` of the followed device). It is a real gap (§7.3) but a separate feature.
- NG5. **Not missing `kvs_rev` on firmwares that do not emit it.** If Gen3 2.2.2 does not emit it,
  the fallback is a CLI-side restart (§15 Q1), not a polling loop in the scripts.
- NG6. **Making the emulator's own `KVS.Set` emit `kvs_rev` automatically.** Tests inject it
  explicitly. Automatic emission would start firing `heater.js`'s and `ip-watchdog.js`'s status
  handlers in tests that do not expect it today.

## 4. Quality drivers

The relevant attributes from the reference and the shelly skill are heap (one ~19 to 23 KB pool
shared by all scripts), the per-script budget (5 timers, 5 event subscriptions, 5 status
subscriptions, 5 concurrent RPCs, 10 MQTT subscriptions) and "devices keep working without the
daemon". This feature adds:

1. **Startup heap, independent of house size.** When `blu-listener.js` starts on a Gen3 Mini with
   one follow entry and N retained BLU topics on the broker, the settled-startup minimum of
   `mem_free` stays within about 1 KB of the steady-state value *(target, to be measured; §14)* and
   the task queue never holds more than a handful of entries, for any N.
2. **Reload latency and cost.** When `myhome ctl follow blu` writes `follow/shelly-blu/<mac>`, the new
   value is in `STATE.follows` within one RPC round trip of the `kvs_rev` notification. When anything
   else writes KVS, the script spends one `KVS.GetMany` and no deferred events.
3. **No false switch-on at start.** When the script restarts (Script.Stop/Start, nightly script
   update, device reboot), a retained `motion: 1` from before the restart does not call `Switch.Set`.
4. **Testability.** A test that drives a reload the way a device does fails on `origin/main`
   `55c6e53b` and passes after the change.

## 5. Fit

**It fits the existing architecture.** No new module, no new topic, no daemon change, no payload
change. The work is:

- changes inside the three scripts (trigger, loader, init order, guard removal);
- a **test-infrastructure increment in the goja emulator** (`pkg/shelly/script`): a working
  `Shelly.addStatusHandler` with a `StatusInjector` channel, a `kvs_rev` counter for external writes,
  and `match` support in `KVS.List`/`KVS.GetMany`. This is the only part that changes shared code. It
  is needed because the reload signal cannot be delivered in tests at all today;
- one convention correction in the shelly skill and `CLAUDE.md` (§12): the "`reloading` guard +
  re-queue" pattern is replaced by "build a new map and swap it in one statement".

Size flags: one **new test file** (`status-listener.js` has no tests today) and the emulator
increment above. Nothing else grows beyond what the issues ask.

## 6. Proposed design

### 6.1 The shared reload ("swap reload"), identical in all three scripts

State added to `STATE`: `loading` (a reload RPC is in flight), `loadAgain` (a `kvs_rev` arrived
while it was in flight), `loadStartedAt` (`Date.now()` when it was issued), `loaded` (the first load
has completed). `STATE.follows` always holds a **complete** map, the old one until the new one is
ready.

```
onStatus(status)             // Shelly.addStatusHandler; body wrapped in try/catch in place
  if component === "sys" and "kvs_rev" in delta: requestReload()

requestReload()
  if loading and (now - loadStartedAt) < CONFIG.loadStaleMs: loadAgain = true; return
  loading = true; loadStartedAt = now
  Shelly.call("KVS.GetMany", {match: CONFIG.kvsPrefix + "*"}, onGetMany)

onGetMany(resp, errCode, errMsg)
  loading = false
  if errCode: log; keep STATE.follows as it is
  else:       STATE.follows = parseFollows(resp)        // one assignment: the swap
  if not loaded: loaded = true; onFirstLoad()
  if loadAgain: loadAgain = false; requestReload()
```

The points that matter:

- **Trigger.** Any `sys` delta with `kvs_rev`. The delta names no key, so every write on the device
  triggers a reload, including identical-value writes and other scripts' and the daemon's writes
  (measured on 1.7.5). The `"kvs"` event-handler branch is **removed** from all three scripts: on 1.7.5
  it never fires, and on 2.2.2 it did not reload (#984).
- **Cheap.** One RPC (`KVS.GetMany` with `match`) replaces `KVS.List` + K × `KVS.Get`. The response
  holds only this script's keys (K small, ~150 bytes each *(inferred)*) and is parsed in a single
  callback. Nothing is queued and no event is deferred.
- **Coalesced, not debounced.** With at most one reload in flight and at most one queued
  (`loadAgain`), a burst of M writes costs at most 2 RPCs while one is outstanding, with no timer. A
  time-based debounce would cost a timer slot (or chained queue hops) and add latency to every edit,
  for no extra bound (§9.4).
- **Lost-callback escape.** If a `Shelly.call` callback never arrives, `loading` would stay true and
  every later reload would be coalesced forever. `CONFIG.loadStaleMs` (e.g. 30 s) lets the next
  trigger issue a fresh call. It needs no timer: it is only checked when a trigger arrives.
- **Errors keep the old map.** This matters most for `blu-publisher.js`, where an empty map means
  "publish everything". Today's `KVS.List` error path also keeps the old map, so this is parity.
  There is no retry timer. The next `kvs_rev` retries.
- **Response shape.** `parseFollows` accepts `items` either as an array of `{key, value}` or as an
  object keyed by name. The Go client already handles both (`kvs.FlexibleMap`), which suggests both
  have been seen *(inferred)*. It keeps the existing per-key prefix check and per-entry validation
  (the field logic of today's `onProcessKvsKeyResponse` moves into one `parseFollowEntry(key,
  value)`). If the response reports `total` greater than the items received, it continues with
  `offset` into the **same new map** and swaps only after the last page. K is small, so this path is
  not expected to run *(inferred)*.
- **Ordering at init.** The status handler is registered **before** the first `requestReload()`. A
  write that lands before registration is included in the first `GetMany`, which is issued after it.
  A write that lands after registration sets `loadAgain`. So no write in between can be missed.
- **No self-trigger.** None of the three scripts writes KVS, so their reloads never bump
  `kvs_rev`. If a later change makes one of them write KVS, each write costs one extra reload. That is
  bounded, not a loop, because a reload does not write.
- **Calls `Shelly.call` straight from the status handler**, as `heater.js` does. That is one level of
  nesting and one RPC slot.

### 6.2 `blu-listener.js`

Init order (replaces lines 427–431):

1. `log("Script starting...")`
2. `Shelly.addStatusHandler(onStatus)`
3. `Shelly.addEventHandler(onEventData)`: local `shelly-blu` events and input cancels, as today.
   Before the first load the map is empty, so a local event is ignored, just as one arriving before
   `addEventHandler` is today. No auto-off timer exists yet, so a cancel does nothing.
4. `requestReload()`
5. `onFirstLoad()` → `queueTask(subscribeTask)`

`subscribeTask`: if `MQTT.isConnected()` is false and fewer than `CONFIG.mqttWaitTasks` tries have
been made (e.g. 150, about 30 s), it re-queues itself. That is one task, so the queue stays
bounded. Otherwise it does `log("Subscribing to", topic)`, then `STATE.replayUntil = Date.now() +
CONFIG.replayMs`, then `MQTT.subscribe(topic, onMqttMessage)` **as the last statement**. Today's code
logs on the line after the subscribe, which breaks kill-list rule 3. Waiting for the connection
anchors the replay window to when the broker can actually replay. At boot, scripts may start before
MQTT connects *(inferred; §15 Q6)*.

`onMqttMessage(t, m, r)`, still wrapped in place:
`if (Date.now() < STATE.replayUntil) { STATE.replayDropped++; return; }` comes **before**
`handleBluEvent`, and so before `JSON.parse`. During the replay burst, the N retained messages then
cost only the strings the firmware already allocated, whether or not their sensor is followed. This
is what keeps startup heap flat with N without per-MAC subscriptions (§9.3). A single log line
reports `replayDropped` once, on the first message after the window.

`handleBluEvent`: the `STATE.reloading` block (lines 303–306) is removed. The rest is unchanged.

Removed: `STATE.reloading`, `loadFollowsFromKVS`, `onKvsListResponse`, `processKeysSequentially`,
`processKvsKey`, `onProcessKvsKeyResponse` (their field logic survives in `parseFollowEntry`). The
task queue itself is unchanged. Without the re-queue it holds the subscribe task and the
`Switch.Set` tasks, which is the same steady-state use as today.

**The replay window `CONFIG.replayMs`.** Its value comes from measurement (§15 Q4): about three times
the measured replay-burst duration, and at least 2000 ms *(proposed, unmeasured)*.

- What it costs: a live motion from a followed sensor that reaches the broker during the window, on
  the MQTT path, is ignored. That is at most one missed switch-on per (re)start, until the sensor's
  next advertisement. Local `shelly-blu` events come from a co-located publisher and are always
  live, so the window does not apply to them.
- Why ignore rather than act: the retained copy's age is unknown and may be hours. The script's only
  action is switching a light on, and acting is the likely cause of the observed false switch-on. A
  missed real event costs one late switch-on. The owner confirms this trade in §15 Q7.
- Reconnects: after an MQTT reconnect the firmware resubscribes, and the broker replays every
  retained message again *(inferred from MQTT clean-session semantics; §15 Q6)*. If that is
  confirmed, reopen the window from `MQTT.setConnectHandler`. That handler is in the Shelly script
  docs *(inferred)*, but it is not used or emulated in this repo. Not built until Q6 is answered.

### 6.3 `blu-publisher.js`

- `addEventHandler(onEventData)` is **removed**. It handled only `"kvs"` and logged `script_stop`.
  `addStatusHandler(onStatus)` replaces it (event handlers 1 → 0, status handlers 0 → 1).
- The loader becomes the shared reload with `match: "publish/shelly-blu/*"`. On error it keeps the old
  map, so a transient failure never flips the device into publish-all.
- **Separable (#276 part): start the BLE scanner from `onFirstLoad()`**, on success or failure,
  instead of at init. Today the map is empty during the startup load, which means publish-all. So
  every sensor heard in that window is published (retained), and followed sensors get no local
  `emitEvent`. Starting the scanner after the load closes that window. If the first load fails, the
  scanner still starts, in publish-all mode as today.
- No guard, no task queue, no change to the payload or the retain flag.

### 6.4 `status-listener.js`

- The event handler stays (`remote-input-event`, `input:*`, `script_stop`). Its `"kvs"` branch is
  removed and `addStatusHandler(onStatus)` is added.
- The loader becomes the shared reload with `match: "follow/status/*"`.
- **Separable (#276 part): subscribe `+/events/rpc` from `onFirstLoad()`**, with the subscribe as
  the last statement of its function and the callback body wrapped in try/catch **in place**. Today
  the callback is unwrapped (kill-list rule 2) and a log follows the subscribe (rule 3). Both fixes
  are on lines this change rewrites anyway.
- No replay window. `+/events/rpc` carries NotifyStatus/NotifyEvent, which devices publish
  non-retained *(inferred; §15 Q9)*.

## 7. Guard design for the three scripts (the #276 answer)

### 7.1 The principle

A guard is needed only when a handler can read **half-built** state. All three loaders build a new
map and install it with one assignment, so a handler that runs during a reload reads the previous,
complete map. In that setting the `reloading` + re-queue guard protects nothing at runtime. At
startup it does harm: it defers before it can classify the event, it defers without bound, and its
deferred tasks re-defer themselves (#985).

What G5 asks for, with the swap: an event from a followed sensor during a runtime reload is handled
against the old map. If the entry is unchanged, the result is correct. If the entry is being added,
the event is ignored. If it is being changed, the event is handled with the old thresholds. If it is
being removed, the event is acted on one last time. Each outcome is the one the event would have
had if it had arrived just before the edit, and the window is one RPC round trip. No event is lost
or stuck. At **startup** the old map is empty, so that is where losses would happen. The answer
there is **ordering** (subscribe or scan only after the first load), not deferral.

### 7.2 Per script

| script | guard | startup rule | runtime reload |
|---|---|---|---|
| `blu-listener.js` | **none**: remove `reloading` and the re-queue | subscribe MQTT after the first load; replay window | swap |
| `blu-publisher.js` | **none** | start the BLE scanner after the first load (separable) | swap; keep the old map on error |
| `status-listener.js` | **none**: do not add #276's guard | subscribe `+/events/rpc` after the first load (separable) | swap |

### 7.3 Why #276's guard would be worse than nothing in `status-listener.js`

`+/events/rpc` carries every NotifyStatus and NotifyEvent of every Gen2 device on the broker,
dozens of devices. A re-queue guard would defer the whole house's event stream, not one message per
sensor. `status-listener.js` also has no task queue, so adding one would cost a timer slot.

The remaining gap: a state change of a followed device published during the startup window is lost.
In "full" mirror mode that leaves the local switch out of step until the next change. Today's code
has the same gap, over a longer window (`KVS.List` + K × `KVS.Get`). This design shortens it to one
RPC round trip. Closing it needs a startup resync (NG4).

**Recommendation for #276:** close it as superseded by this design, or re-scope it to the two
"separable" startup-ordering items in §6.3 and §6.4. Owner's call (§15 Q10). The #984 part of the
publisher and status-listener changes (the `kvs_rev` trigger and the swap reload) is required by
#984 whatever #276 becomes.

## 8. Resource budget per script

"Before" is `55c6e53b`, read in the code. "After" is this design. Counts are per script. Heap figures
are not measured (§14).

| | `blu-listener` before | after | `blu-publisher` before | after | `status-listener` before | after |
|---|---|---|---|---|---|---|
| timers (limit 5) | task queue (1, while non-empty) + one auto-off per switch with a pending off (1 on a Mini, 2 on a 2-channel) → ≤ 3 | same, ≤ 3 (the MQTT wait uses the queue) | 0 | 0 | one auto-off per switch | same |
| event handlers (5) | 1 | 1 | 1 | **0** | 1 | 1 |
| status handlers (5) | 0 | **1** | 0 | **1** | 0 | **1** |
| MQTT subscriptions (10) | 1 | 1 | 0 | 0 | 1 | 1 |
| BLE scanner subscriptions | 0 | 0 | 1 | 1 | 0 | 0 |
| concurrent RPCs (5) | KVS chain 1 + queued `Switch.Set` ≤ 1–2 | reload ≤ 1 + `Switch.Set` ≤ 1–2 | 1 per reload, **not** single-flight, so overlapping reloads can stack | ≤ 1 | chain 1 + unqueued `Switch.Set`/`Toggle` per message | reload ≤ 1 + same |
| startup queue | ~(keys listed + 1) × N closures | 1 subscribe task + `Switch.Set` tasks | n/a | n/a | n/a | n/a |
| transient heap per reload | List response + K × Get responses, spread over K × N × 200 ms | one `GetMany` response, ~K × 150 B *(inferred)* | same pattern | same | same pattern | same |

Code size: three loader functions are replaced by one parser and three small reload functions in each
script. That is roughly neutral *(inferred)*. `pool-pump.js`'s `--no-minify` limit is not involved:
these scripts are far below 65535 bytes.

## 9. Alternatives considered

### 9.1 Keep the List + K × Get chain and the guard; only switch the trigger to `kvs_rev`

*Strongest form:* the smallest diff. It fixes #984 on its own, keeps the documented pattern, and
touches no emulator code beyond the status handler.
*Why it loses:* every unrelated KVS write on the device would start a full chain with `reloading`
set, so every BLU event would be re-queued for its duration. The #985 backlog would come back at
runtime, at every marker write (G2). Debouncing would reduce how often that happens, not the backlog
each time.

### 9.2 Etag fingerprint: `KVS.List {match}` first, fetch values only on a difference

*Strongest form:* `KVS.List` returns keys and content-derived etags without values (measured on 1.7.5:
an identical value keeps its etag). An unrelated write then costs a smaller response and no map
rebuild, and the script can log "unchanged" precisely.
*Why it loses:* it needs two RPCs whenever something did change, plus a cached etag map and the
comparison code, all to avoid parsing K small values. That is the wrong trade on a heap-limited
device while the `kvs_rev` rate is believed to be low. It becomes the next step if §15 Q5 shows a
high rate.

### 9.3 Per-MAC subscriptions in `blu-listener.js` (the #985 suggestion)

*Strongest form:* the broker does the filtering. Heap and CPU are bounded by K followed sensors by
construction, and the script never wakes for the other sensors' advertisements, at startup or at
runtime.
*Why it loses, for now:*
- It depends on `MQTT.unsubscribe` freeing a slot, which is unknown on both firmwares (§2.6).
- It caps follows at 10 per script.
- Each newly added follow triggers a retained replay at runtime, so the window would be needed at
  every subscribe.
- Kill-list rule 3 forces one queued task per subscribe.
- It adds a subscription diff to a heap-limited script.

The replay-window drop before `JSON.parse` already makes the startup burst cost only the firmware's
own strings, for any N. Build per-MAC subscriptions only if §14 arm B still shows heap growing with N.

### 9.4 Time-based debounce of `kvs_rev`

*Strongest form:* it collapses a burst of writes, such as a script update writing several markers,
into one reload.
*Why it loses:* it needs a timer slot (or chained queue hops) and delays every legitimate edit.
Single-flight with one trailing reload already bounds a burst to 2 RPCs while one is in flight, with
no timer.

### 9.5 A timestamp in the publisher payload, and an age check in the listener

*Strongest form:* deterministic, with no timing heuristic. It also matches Rule 3's "retained topics
carry their own age", and the daemon could use it.
*Why it loses for this change:*
- It changes a payload consumed by the daemon and the heater scripts. The field is additive, but it
  still has to be checked.
- Device clocks need SNTP, whose default servers are on the internet. After a reboot without
  internet the clock may be unset, so the listener still needs a rule for "age unknown" (Rule 1).
- Rule 3 requires a `mem_peak` before/after measurement on every publisher's hardware.
- Every publisher must be updated before any listener can rely on the field.

It is the follow-up if the window proves unreliable (§15 Q7).

### 9.6 `retain=false` in the publisher

It would remove the replay at the source. It loses because the daemon's sensor cache and the heater
scripts need the retained last value at (re)connect (§2.5).

### 9.7 Keep deferring, but cap the deferred queue

*Strongest form:* it keeps the documented pattern and bounds the heap.
*Why it loses:* the script still cannot tell followed from unfollowed before deferring. The cap fills
with the N unfollowed sensors' replays, and a followed sensor's live event is the one dropped. That is
worse than ordering, which never needs to defer.

## 10. Consequences

**Better.**
- Reload works on 1.7.5 (measured trigger), and on 2.2.2 if Q1 holds.
- `blu-listener.js` startup takes one RPC instead of K × N × 200 ms, and the queue stays flat.
- No false switch-on from retained messages.
- `blu-publisher.js` loses its startup publish-all window and one event handler.
- Two kill-list violations are fixed.
- Tests exercise the real signal.
- The emulator gains a working status handler, which `heater.js`'s `kvs_rev` path can use later.

**Worse.**
- A live MQTT motion within the replay window after a (re)start is ignored.
- Every KVS write on the device costs each of these scripts one `KVS.GetMany`.
- The design now depends on `KVS.GetMany` with `match` existing on each firmware (Q2).
- `replayMs` is a timing parameter. It is derived from measurement and may need retuning on slower
  devices.

**Harder to change later.** The replacement convention (swap, no deferral) becomes the rule that
other follow-style scripts are reviewed against. If per-MAC subscriptions are added later, the
replay window must move from "at startup" to "at each subscribe".

## 11. Cross-cutting concerns

- **Security and privacy.** Not affected: no new topic, no new data, and only KVS reads. The tests and
  the measurement plan use fake, locally administered MACs. Nothing here names network details.
- **Observability.** Short log lines (under 80 characters, per field-discipline): "reload: K follows"
  when the map changes, "reload error: <code>", and one "ignored R replayed msgs" after the window.
  No new event in `events.db`. A false switch-on would still show as a `switch.on` there (§15 Q13).
- **Failure modes.**
  - `GetMany` error: keep the old map; the next `kvs_rev` retries.
  - First load fails: `blu-listener` subscribes with an empty map and is inert until the next KVS
    write (same as today); `blu-publisher` publishes everything (same as today).
  - Lost callback: the stale escape (§6.1).
  - No `kvs_rev` on some firmware: no reload, which is today's bug, with a CLI fallback (§15 Q1).
  - MQTT down at start: the subscribe waits about 30 s, then subscribes anyway.
- **Daemon-optional (Rule 2).** Unchanged. No dependency on the daemon is added.
- **Push, not poll (Rule 3).** Unchanged. The reload reads the device's own KVS in response to a
  pushed status change.
- **Rollout.** Scripts reach devices through `ctl shelly script update` or the package postinst.
  Per CLAUDE.md that push is not a no-op, so use the release procedure there. Deploy `blu-listener.js`
  first to the Gen3 Mini where the bug was seen (owner-run). The three scripts are independent and no
  payload changes, so their order does not matter. Rollback: the previous build of the script.
  Migration: none, KVS keys are unchanged.

## 12. Impact on existing conventions

- **Reversed:** `.claude/skills/shelly/references/scripting.md`, "Deferring events during async state
  rebuilds", and `CLAUDE.md`'s "Async state rebuild guard" bullet, which `.claude/skills/shelly/
  references/storage.md` ("follow-style scripts", last bullet) repeats. Proposed replacement rule:
  *build the new state in a separate object and install it in one assignment; then handlers read the
  previous complete state and need no guard. Defer an event only if it must read half-built state,
  and then only after classifying it, and with a bound.* The edit belongs to the implementing PR,
  because that PR removes the pattern's only user.
- **Corrected:** `storage.md` step 3 ("a KVS change event re-runs the loader") and its sketch, which
  listens for `info.component === 'kvs'`. On 1.7.5 the signal is `sys.kvs_rev` in a status handler.
  The sketch also uses `KVS.List {}` + per-key `KVS.Get`, where `KVS.GetMany {match}` is the
  better default.
- **Restored:** kill-list rules 2 and 3 in `status-listener.js`, and rule 3 in `blu-listener.js`.
- **Emulator:** `addStatusHandler` goes from placeholder to working. Existing tests of `heater.js`,
  `heater-controller.js` and `ip-watchdog.js` are unaffected, because nothing dispatches to status
  handlers unless a test uses `StatusInjector`.

## 13. Test plan (emulator)

### 13.1 Emulator increment (`pkg/shelly/script`)

- E1. `Shelly.addStatusHandler(cb, ud)` stores callbacks. A new `DeviceState.StatusInjector chan
  []byte` is forwarded through the event loop, like `EventInjector`, to every status handler. The
  payload is the device shape: `{"component":"sys","name":"sys","delta":{"kvs_rev":N}}`.
- E2. Test helpers on `DeviceState`: `WriteKVSExternal(key, value)` and `DeleteKVSExternal(key)`.
  They mutate KVS under the existing lock, increment a `kvs_rev` counter, and send one `sys` delta on
  `StatusInjector`, once per call, identical value included, as measured.
- E3. `kvs.list` and `kvs.getmany` honour `match` with `*`. Today `getmany` ignores parameters and
  `list` honours only `prefix`. Whether `list` should also **ignore** `prefix` follows Q3: if the
  firmware ignores it, the emulator should too, so it stops hiding the cost.
- E4. A per-method call counter (`DeviceState.CallCount("kvs.getmany")`) so tests can assert cost.
- Not possible in the emulator, and left to the device: coalescing (the emulator's KVS callbacks run
  synchronously inside `Shelly.call`, so a reload never overlaps anything), heap, stack depth, real
  retained-replay timing.

### 13.2 Tests: each one fails on `55c6e53b`

`blu/blu_listener_test.go`:

- L1, **add**: replaces `TestBluListener_KVSReloadPicksUpNewFollow`. Start with no follows, then
  `WriteKVSExternal(follow)`, then motion turns the switch on. It fails today because no `"kvs"` event
  is injected.
- L2, **change** (the owner's case): `illuminance_max` 20, motion at 30 lux, the switch stays off.
  Then `WriteKVSExternal` with max 35, motion at 30 lux, the switch turns on.
- L3, **remove**: `DeleteKVSExternal`, then motion leaves the switch off.
- L4, **unrelated write is cheap**: `WriteKVSExternal("script/blu-listener", ...)`, then
  `CallCount("kvs.getmany")` goes up by exactly 1, no `kvs.get` call is made, and the follow still
  works.
- L5, **retained replay does not switch on**: a broker double (in the style of `poolPumpBroker` in
  `pool_pump_proxy_test.go`) replays a retained `motion: 1` for the followed MAC at subscribe time.
  It is stored under the filter key `shelly-blu/events/#`, because `MockClient` matches topics
  exactly and the emulator passes the filter as the callback topic. The switch stays off through the
  window. A live publish after the window turns it on. Today the replay turns it on.
- L6, **startup backlog is bounded**: the double holds 50 retained messages for unfollowed MACs, plus
  one follow entry. Assert that the subscription happens after the first `GetMany` (the double
  records the order). Assert that `TASK_QUEUE.length` stays ≤ 3: a `ScheduleEvalInjector` snippet
  copies it into `Script.storage` at a few instants. Assert that a local motion event for the followed
  MAC is acted on within 1 s of start. Today the queue reaches about 100.
- Shorten `replayMs` in tests by rewriting the `CONFIG` literal in the loaded source, so they do not
  wait two or more seconds.
- G5 is proven by construction (the swap) and by L2. With synchronous emulator callbacks a reload
  cannot overlap an event, so no emulator test can show the overlap itself.

`blu/blu_publisher_test.go`:

- P1, **add**: start in publish-all, then `WriteKVSExternal("publish/shelly-blu/<A>")`. `emitData(B)`
  is then not published, and `emitData(A)` is.
- P2, **remove**: `DeleteKVSExternal`, and the script is back in publish-all.
- P3 (separable): the scanner still starts exactly once when it starts from `onFirstLoad`.

New file, `status-listener.js` (its own small package next to `blu/` and `smoke/`, so it gets its
own test binary, as in #552):

- S1, **add**: `WriteKVSExternal("follow/status/<dev>", {switch_id: "switch:0", follow_id:
  "switch:0"})`. A NotifyStatus from `<dev>` with `switch:0.output = true` is published on the exact
  key `+/events/rpc`, and the local `switch:0` turns on.
- S2, **remove**: `DeleteKVSExternal`, and the same NotifyStatus no longer mirrors.

### 13.3 Confirmation (review questions)

- Does any of the three scripts still contain `"kvs"` event handling, `STATE.reloading`, or a
  `queueTask` that re-queues an incoming event? (Grep; none expected.)
- Is `MQTT.subscribe(...)` the last statement of its function, and is every handler body wrapped
  in place?
- Is the status handler registered before the first `requestReload()`?
- Do L1–L6, P1–P2 and S1–S2 fail on `55c6e53b` and pass on the branch? Reviewers should run them on
  both, through `make test` per CLAUDE.md, in the background.
- Before #984 is closed: is there device evidence from the Gen3 2.2.2 (§14.4), and not only from
  `development`?

## 14. Device measurement plan

### 14.1 Device and preconditions

The device is `development` (Plus1, firmware 1.7.5). Its standing authorization covers uploading,
starting, stopping and deleting scripts, writing KVS under the script's own prefix, and rebooting at
any time. Restoring it afterwards is mandatory. It is **not** the Gen3 2.2.2 where the bug was seen
(§14.4).

- Capture the before-state to a file: `Script.List` (ids, enable, running), `Script.GetStatus` of
  each script, and the full KVS list (paged).
- **The three-enabled-scripts limit.** The baseline is `watchdog.js` running, `myhome-link.js`
  stopped and `pool-pump.js` running. If three are enabled, a fourth cannot be enabled (`-108`). In
  that case disable `myhome-link.js` for the session (it is stopped anyway) and re-enable it at the
  end. Keep the same resident set in every arm.
- Fake follow entry: `follow/shelly-blu/02:00:00:00:98:41`, a locally administered MAC that no
  sensor uses, value `{"switch_id":"switch:0","auto_off":5,"illuminance_max":20}`. No real event
  matches it, so no `Switch.Set` is issued (and `development`'s output is not wired anyway).
- Count N, the number of retained topics under `shelly-blu/events/#`, with a read-only MQTT client
  just before the arms.
- Keep UDP debug **off** during heap samples. Turn it on only for the log-count step in §14.3, then
  off again.
- Run one experiment on `development` at a time, and no `make test` on the same machine meanwhile.

### 14.2 Startup arms (reboot before each arm: kill-list rule 6)

- **Arm A:** `blu-listener.js` at `55c6e53b`, minified, as in production.
- **Arm B:** the new build, minified.

For each arm:

1. Reboot, wait 60 s, and sample every script's `Script.GetStatus` as the baseline.
2. Upload and start `blu-listener.js`.
3. Sample its `mem_used`, `mem_peak` and `mem_free` at +2, +5, +10, +20, +40 and +60 s.
4. At +5 s and +20 s, send one wrapped, `typeof`-guarded `Script.Eval` that returns `TASK_QUEUE.length`
   and `TASK_INDEX`, plus `STATE.loaded` and `STATE.replayDropped` in arm B. Use the same probe count
   in both arms, because probes allocate.
5. Report the minimum `mem_free` and the settled `mem_peak` (read 20 s or more after start, per the
   skill).

Expected, as hypotheses to confirm or refute:

- Arm A: the queue grows to about 2N, `mem_free` dips by several KB (the owner saw about 12 KB on the
  Gen3), and the load completes only after about N × 200 ms or more.
- Arm B: the queue stays ≤ 3, `mem_free` dips by about 1 KB or less, `loaded` is true at +2 s, and
  `replayDropped` is about N.

**Scaling with N.** Both arms run at the house's real N. Arm B's flat queue and `replayDropped ≈ N`
show the mechanism does not hold anything per message. Actually varying N would need synthetic
retained topics under `shelly-blu/events/`, which the daemon's BLU listener would ingest as devices.
That is not proposed without the owner's consent (§15 Q11).

### 14.3 Runtime steps (arm B, same session, no reboot)

- R1, **change** (#984 on 1.7.5): `KVS.Set` the fake entry's `illuminance_max` from 20 to 35. Within
  2 s, a wrapped probe of `STATE.follows["02:00:00:00:98:41"].illuminanceMax` returns 35.
- R2, **burst**: 10 back-to-back `KVS.Set` calls with an identical value. Each one bumps `kvs_rev`,
  as measured. With UDP debug on, count the "reload" log lines. Expect 10 or fewer, and 2 if the
  writes all land within one RPC round trip. Check that `mem_peak` does not move. This is the only
  place coalescing can be observed.
- R3, **delete**: `KVS.Delete` the fake entry, and the probe shows an empty map.

Restore: delete the fake KVS key and the `blu-listener.js` script, re-enable `myhome-link.js` if it
was disabled, reboot, and diff `Script.List` and the KVS list against the before-state. Report
which fields are identical.

### 14.4 Gen3 Mini 2.2.2 (needs the owner)

That device is outside the standing authorizations. It needs to be run by the owner, or explicitly
authorized:

1. The Q1 probe.
2. Arm B with the real follow entry, sampling `mem_free` before, during and after startup in the same
   way as the owner's #985 numbers, for a direct comparison.
3. R1 with a real threshold change.

Under the repo's closing rule, #984 and #985 close only on this evidence.

## 15. Open questions

Each one lists the cheapest way to settle it. Q1–Q4 should be answered before implementation starts.

- **Q1. Does Gen3 2.2.2 deliver `sys.kvs_rev` to a script's status handler?** This blocks #984 on
  that device.
  - Cheapest first look (read-only): watch `<device-id>/events/rpc` while running `ctl follow blu`,
    which the owner does anyway. A NotifyStatus with `sys.kvs_rev` shows the firmware tracks it,
    which is a strong hint but not proof for script handlers.
  - Proof: the same probe script as on `development`.
  - Does the difference matter? Only for the trigger. A `"kvs"` event on 2.2.2 would be irrelevant,
    since the design no longer listens for one. A differently shaped delta would mean adjusting one
    predicate.
  - If there is no `kvs_rev` at all, the fallback is a CLI change: `ctl follow blu`, `ctl blu publish`
    and `ctl follow shelly` restart the script after writing. That is a separate decision, and the
    restart's replay is now harmless.
- **Q2. Is `KVS.GetMany` with `match` available inside scripts on 1.7.5 and 2.2.2, and what is its
  shape** (`items` as an array or an object; `total`, page size)?
  - Cheapest: one read-only RPC on `development` (`KVS.GetMany {"match":"follow/shelly-blu/*"}` through
    `shelly_call`), plus one `JSON.stringify(resp)` line from the probe script.
  - If it is unavailable: use `KVS.List {match}` + sequential `KVS.Get` **into a new map, swapped at
    the end**. That is slower, but still needs no guard (§7.1).
- **Q3. Does the firmware ignore `prefix` in `KVS.List`?**
  - Cheapest: on `development`, compare the key counts of `KVS.List {"prefix":"follow/shelly-blu/"}`
    and `{"match":"follow/shelly-blu/*"}`.
  - It decides E3 and how to read the owner's #985 numbers. The design uses `match` either way.
- **Q4. How long does the retained burst last after subscribe, and does the callback carry any
  retain indication?** This sets `replayMs`.
  - Cheapest: a probe script on `development` that subscribes to `shelly-blu/events/#` and records
    `Date.now()` at the subscribe and at each message for 10 s, plus `arguments.length` and the type
    of the third argument. Read the results through a wrapped `Script.Eval`. The subscription is
    read-only.
  - If a retain flag does exist, use it instead of the window.
- **Q5. What is the observed `kvs_rev` rate on devices that run these scripts?** It is not in
  `events.db` *(inferred: the daemon observes `sys.kvs_rev` in `myhome/daemon/watch/mqtt.go` but does
  not persist it)*.
  - Cheapest: count `sys.kvs_rev` deltas on the Gen3's `<id>/events/rpc` for 24 h with a read-only
    MQTT client.
  - It decides whether §9.2 is ever needed. Expected to be low (markers at script updates, the setup
    marker) *(inferred)*.
- **Q6. Are retained messages replayed again after an MQTT reconnect? Does a subscribe made before
  connecting deliver its replay at connect? Does `MQTT.setConnectHandler` exist on both firmwares?**
  - Cheapest: leave the Q4 probe running across a natural broker restart. Do not force one: MQTT
    configuration is not authorized.
  - It decides whether to reopen the window on connect.
- **Q7. Owner's judgment: accept the replay window** (at most one ignored live MQTT motion per
  (re)start), **or invest in the payload timestamp (NG1, §9.5)?** The issue allows "or state why it
  should switch on". This design states why it should not.
- **Q9. Is anything on `+/events/rpc` retained on this broker?** Cheapest: a read-only, retained-only
  read of `+/events/rpc`. If yes, `status-listener.js` needs the same window.
- **Q10. #276: close it as superseded, or re-scope it** to the startup-ordering items in §6.3 and
  §6.4?
- **Q11. Synthetic retained BLU topics, to show scaling with N?** The daemon would ingest them as
  devices, and cleanup would mean empty retained publishes plus a daemon DB cleanup. Default: no.
- **Q13. What is the observed rate of #985's false switch-on?** Per CLAUDE.md, a mitigation states
  its failure's rate. Cheapest: one `events.db` query for `switch.on` on the Gen3 Mini within 30 s of
  a restart proxy (`config_changed`, per `.claude/skills/shelly/references/api.md`, "After the fact"),
  over the 90-day window.

(Q8 and Q12 from drafting were merged into Q7 and Q4.)

## 16. Out of scope

- Everything in the non-goals: payload timestamp, per-MAC subscriptions, the retain flag, the
  status-listener resync, polling fallbacks, and automatic `kvs_rev` from the emulator's `KVS.Set`.
- `status-listener.js` issuing unqueued `Switch.Set`/`Toggle` per message, which can exhaust the
  5-RPC budget under a burst. This is an existing risk and a separate issue.
- `blu-listener.js`'s `log("Handling event: ", eventData)`, which runs `JSON.stringify` on every
  event, status and input included, on the hot path. It is a plausible heap cost and a separate
  issue, measured first.
- After a restart while the light is on, the pending auto-off is lost, so `lightOnByUs` is false. If
  the lux is above `illuminance_max` because the light itself is on, later motion neither extends
  nor sets a timer, and the light can stay on. This is a separate issue, and it predates this design.
- `blu-publisher.js`'s use of `const`/`let`, against the "use `var`" rule.
- Applying the coalesced reload to `heater.js` and `heater-controller.js`, which reload on every
  `kvs_rev` today and work.
- Asynchronous KVS callbacks in the emulator, which would let tests show coalescing.

## 16. Measured answers (2026-12-24, `development`, Shelly Plus1, firmware 1.7.5)

Measured with a probe script on `development` after this design was written. These are Plus1 1.7.5
results; none of them has been checked on the Gen3 2.2.2.

- **Q1 (trigger):** on 1.7.5, every `KVS.Set` (new key, changed value, identical value) and every
  `KVS.Delete` (by RPC or from inside the script) gives one status-handler notification
  `{component: "sys", delta: {kvs_rev: N}}`, and no event-handler event at all. Gen3 2.2.2: still open.
- **Q2 (`KVS.GetMany` with `match`, inside a script):** available. Callback result is an object
  `{items: [...], offset, total}` with `items` an array of `{key, ...}`. `match` filters `items`
  (`script/w*` returned only `script/watchdog`), but `total` was 29 for both `script/w*` and
  `script/pool-pump/*`, which is the size of the whole store, not the number of matches. One call
  for `script/pool-pump/*` (26 matching keys) returned 23 items at offset 0, so **results are paged**
  and `total` cannot be used as the match count. Paging must continue from `offset + items.length`
  until a page comes back empty (or define and test an equivalent rule). With 1 to 3 follow entries
  one page is enough, but the code must not assume it.
- **Q3 (`KVS.List` `prefix`):** **ignored** on 1.7.5. `KVS.List {prefix: "script/watchdog"}` returned
  all 29 keys; `KVS.List {match: "script/w*"}` returned 1. So today's
  `KVS.List {prefix: CONFIG.kvsPrefix}` in the scripts lists every key in the store. The emulator
  honours `prefix`, which hides this. Use `match`.
- **Q4 (retained burst, retain flag):** after `MQTT.subscribe("shelly-blu/events/#", cb)` the first
  message arrived 236 ms after the subscribe call and the 14th (last of the burst) at 2527 ms; the
  next messages came later as live traffic. The callback receives 3 arguments, the third
  `undefined` (the userdata slot): **no retain flag**. One sample, on one evening, on one device; the
  burst length depends on the number of retained BLU topics and broker load.
- **Q6 (partial):** `typeof MQTT.setConnectHandler` and `typeof MQTT.unsubscribe` are both
  `"function"` on 1.7.5. Whether retained messages are replayed after a reconnect is still not
  measured.
- Heap of the probe (one subscription, two KVS calls, a handful of counters): `mem_peak` 5740,
  `mem_free` 20342 bytes. This only shows the Plus1's headroom; it says nothing about the scripts.

Q5, Q7, Q9, Q10, Q11, Q13 are unchanged.

## 17. As implemented (2026-12-24, updated after review round 1)

Differences from the design above, all driven by the measurements in section 16:

- **Paging.** `total` is the size of the whole store, so the loader pages from `offset + items.length`
  until a page is empty. On 1.7.5 a reload with at least one entry costs **two or more** `KVS.GetMany` calls
  (the page and the empty page); with no entry it costs one. On 2.2.2 it costs one (see below). Measured offset semantics
  (Plus1, 1.7.5, 26 matching keys in a 29-key store): offset 0 and 1 give 23 items, offset 23 gives 4,
  so `offset` indexes the whole store and the page holds up to 23 matches. `offset + items.length`
  can therefore re-read entries (the map dedupes by key) but never skips one. The cost: when the
  matching keys sit late in the store behind many other keys, the loop re-reads them page after page
  (at most about one page per preceding key); the cap `CONFIG.maxPages` is 40 and logs a warning when
  it truncates. For follow keys, which sort before `script/...`, this is typically 2 calls.
  If the response has no `items` array it is an error and the old map is kept, so the publisher never
  falls into publish-all on a surprise shape. The object form of `items` is not handled.
- **Stale reload.** A generation counter (`STATE.loadGen`) makes a late callback of an abandoned reload
  a no-op. Staleness and the replay window use `Shelly.getUptimeMs()` when it exists, else
  `Date.now()` (SNTP can jump the wall clock right after boot); whether 1.7.5 / 2.2.2 have it is not
  measured.
- **GetMany semantics differ per firmware (measured).** Plus1 1.7.5: `total` is the store size, `offset`
  indexes the store, an empty page ends the list. Mini 1 Gen3 2.2.2 (store of 3 keys, 1 follow): `total`
  is the match count (1), `offset` indexes the matches, and `offset >= total` is error `-103` ("Invalid
  argument 'offset': should be >= 0 and < 1!"), never an empty page; `{match:"*", offset:1}` starts at
  the second key. Offset 0 with zero matches on 2.2.2 is unmeasured (the emulator returns an empty
  page). The loader therefore ends the list when a page is empty, or when `offset + items.length >=
  total` (exact on 2.2.2; on 1.7.5 it can only be reached past the end of the store), and treats an
  error on any page after the first as the end of the list (log line, newMap kept). An error on the
  first page is a failure (old map kept, retry). On 2.2.2 a reload with N matches in one page costs 1
  call. `DeviceState.KVSMatchOffsets` makes the emulator answer as 2.2.2; the reload tests run under both.
- **First-load failure.** With no good map yet, a failed load is retried by a one-shot timer, 5 times,
  5 s apart (`CONFIG.retries`, `CONFIG.retryMs`). `blu-publisher.js` logs a warning that it is
  publishing everything until a list loads. Later failures keep the old map and wait for the next
  `kvs_rev`.
- **MQTT wait.** The polling loop is gone. The subscribe task runs once after the first load. The
  replay window opens at the subscribe if MQTT is connected, and from `MQTT.setConnectHandler` at every
  (re)connect (this covers the reconnect replay of Q6, still unmeasured). Assumptions: the connect
  handler is per script (one callback, set once by `blu-listener.js`) and fires before the retained
  messages arrive; neither is measured. Fallback when `MQTT.setConnectHandler` is missing: the window
  opens at the subscribe whatever the connection state.
- **Replay window.** `CONFIG.replayMs` is 7500: about 3 times the measured burst (14 messages, 236 to
  2527 ms after the subscribe call, one sample).
- **Not built.** The #276 startup-ordering items for `blu-publisher.js` (scanner after the first load)
  and `status-listener.js` (subscribe after the first load, wrapping its MQTT callback).
- **Not done.** The convention edits of section 12 (`scripting.md`, `storage.md`, `CLAUDE.md`).

Resource counts after the change (read in the code), per script:

| | `blu-listener` | `blu-publisher` | `status-listener` |
|---|---|---|---|
| timers (limit 5) | queue timer + auto-off per switch + 1 one-shot load retry: at most 4 | 1 one-shot load retry (was 0) | auto-off per switch + 1 one-shot load retry |
| event handlers | 1 (was 1) | 0 (was 1) | 1 (was 1) |
| status handlers | 1 (was 0) | 1 (was 0) | 1 (was 0) |
| MQTT subscriptions | 1 (after the first load) | 0 | 1 |
| MQTT connect handler | 1 (new) | 0 | 0 |
| concurrent RPCs | reload 1 + `Switch.Set` | reload 1 | reload 1 + unqueued `Switch.Set`/`Toggle` as before |
