// Shelly Script: BLE MQTT listener
// - Subscribes to MQTT topics under "shelly-blu/events/+"
// - Keeps only events whose MAC is followed via KVS keys: follow/shelly-blu/<MAC>
//   Value must be a JSON string: matching documentation below
// - On match: Switch.Set on the configured switch; if auto_off>0, turns it off after N seconds.
//
// Illuminance min/max are plain lux numbers. Percentage-based aggregation is
// handled by the daemon (see issue #249).

/**
 * The KVS value `follow/shelly-blu/<MAC>` must be a JSON string matching this type.
 * @typedef {Object} FollowConfig
 * @property {string} switch_id - The switch ID to be used for turning on the switch.
 * @property {number} auto_off - The number of seconds to wait before turning off the switch.
 * @property {number} illuminance_min - Minimum illuminance in lux (strict >).
 * @property {number} illuminance_max - Maximum illuminance in lux (strict <).
 * @property {string} next_switch - Optional next switch ID to turn on after auto-off.
 * @example
 * {"switch_id":"switch:0","auto_off":500,"illuminance_min":10,"illuminance_max":100}
 *
 * topic: shelly-blu/events/e8:e0:7e:d0:f9:89
 * message: {
 *     "encryption":false,
 *     "BTHome_version":2,
 *     "pid":248,
 *     "battery":98,
 *     "illuminance":57,
 *     "motion":0,
 *     "rssi":-82,
 *     "address":"e8:e0:7e:d0:f9:89"
 * }
 */

var CONFIG = {
  script: "[blu-listener] ",
  eventName: "shelly-blu",
  topicPrefix: "shelly-blu/events",
  kvsPrefix: "follow/shelly-blu/",
  log: true,

  // Retained shelly-blu/events/<mac> messages are replayed by the broker right
  // after MQTT.subscribe and carry no retain flag nor timestamp, so a replayed
  // "motion":1 looks live. They are dropped for replayMs after the subscribe.
  // Measured once (Plus1, firmware 1.7.5, #984): 14 retained messages, the first
  // 236 ms and the last 2527 ms after the subscribe call. replayMs is about 3x
  // that burst, so a bigger house or a slower broker still fits. Cost: a live
  // MQTT motion inside the window is ignored (once per subscribe or connect).
  // The window opens when the broker starts replaying: at the subscribe if MQTT
  // is connected, and from MQTT.setConnectHandler at each (re)connect. The
  // handler is assumed to be per script (one callback, nothing else on the
  // device shares it) and to fire before the retained messages arrive.
  replayMs: 7500,

  // A reload whose RPC callback never came back is abandoned after this long.
  loadStaleMs: 30000,

  // Stop paging KVS.GetMany after this many pages. KVS.GetMany's "offset" indexes the
  // whole store (measured on 1.7.5: 26 matching keys, offset 0 and 1 gave 23 items,
  // offset 23 gave 4), so offset + items.length can re-read an entry (the map
  // dedupes by key) but never skips one, and the empty page ends the loop. The cap
  // is the order of the store size: it only guards a device that never returns an
  // empty page.
  maxPages: 40,

  // First load failed (RPC error or bad response) and there is no good map yet:
  // retry up to `retries` times, `retryMs` apart (one one-shot timer).
  retryMs: 5000,
  retries: 5
};

var STATE = {
  // switchIndex => timerId
  offTimers: {},

  // In-memory cache of follows loaded from KVS by requestReload()
  // KVS keys are set externally via "myhome ctl follow blu" command
  // Each followed MAC has its own KVS key: follow/shelly-blu/<mac>
  follows: {},

  // Reload state (see requestReload). follows is only ever replaced by a
  // complete new map in one assignment, so an event handled during a reload
  // reads the previous complete map and needs no guard or deferral.
  loading: false,
  loadAgain: false,
  loadStartedAt: 0,
  loadGen: 0,
  haveMap: false, // a reload has succeeded at least once
  retries: 0,
  retryTimer: 0,
  loaded: false,

  // MQTT replay window: end (nowMs), messages dropped in it
  replayUntil: 0,
  replayDropped: 0
};

// === TASK QUEUE (SINGLE TIMER FOR ALL SEQUENTIAL OPERATIONS) ===
// Prevents "Too many calls in progress" by dispatching Shelly.call invocations
// one at a time, 200 ms apart. Ported verbatim from pool-pump.js.
var TASK_QUEUE = [];
var TASK_INDEX = 0;
var TASK_TIMER = null;

function processTaskQueue() {
  if (TASK_INDEX >= TASK_QUEUE.length) {
    if (TASK_TIMER) {
      Timer.clear(TASK_TIMER);
      TASK_TIMER = null;
    }
    TASK_QUEUE = [];
    TASK_INDEX = 0;
    return;
  }
  // #480: an uncaught throw inside a queued task used to kill the whole
  // script. Wrapping this single call site protects every queueTask() call.
  var task = TASK_QUEUE[TASK_INDEX];
  TASK_INDEX++;
  try {
    task();
  } catch (e) {
    log("queued task error:", e);
  }
}

function queueTask(task) {
  TASK_QUEUE.push(task);
  if (!TASK_TIMER) {
    TASK_TIMER = Timer.set(200, true, processTaskQueue);
  }
}

function getFollows() {
  return STATE.follows;
}

function setFollows(map) {
  STATE.follows = map || {};
}

/**
 * In-memory follows cache populated from KVS
 *
 * @typedef {Object.<string, FollowEntry>} FollowsMap
 * @typedef {Object} FollowEntry
 * @property {string} switchIdStr        // e.g. "switch:0"
 * @property {number} switchIndex        // numeric index parsed from switchIdStr
 * @property {number} autoOff            // seconds to auto-off; 0 to disable
 * @property {number|null} illuminanceMin // lux threshold (strict >); null = no bound
 * @property {number|null} illuminanceMax // lux threshold (strict <); null = no bound
 * @property {string|null} nextSwitchIdStr      // e.g. "switch:1" for optional chaining
 * @property {number|null} nextSwitchIndex      // numeric index parsed from nextSwitchIdStr
 */

function log() {
  if (!CONFIG.log) return;
  var s = "";
  for (var i = 0; i < arguments.length; i++) {
    try {
      var a = arguments[i];
      if (typeof a === "object") {
        s += JSON.stringify(a);
      } else {
        s += String(a);
      }
    } catch (e) {
      s += String(arguments[i]);
      // Ensure 'e' is referenced so the minifier doesn't drop it and produce `catch {}`
      if (e && false) {}
    }
    if (i + 1 < arguments.length) s += " ";
  }
  print(CONFIG.script, s);
}

function normalizeMac(mac) {
  if (!mac) return "";
  return String(mac).toLowerCase();
}

function parseSwitchIndex(switchIdStr) {
  if (typeof switchIdStr !== "string") return null;
  var parts = switchIdStr.split(":");
  if (parts.length !== 2) return null;
  if (parts[0] !== "switch") return null;
  var n = Number(parts[1]);
  if (isNaN(n)) return null;
  return n;
}

// Adds the follow entry of one KVS item to newMap. Never throws.
function parseFollowEntry(newMap, k, raw) {
  if (k.indexOf(CONFIG.kvsPrefix) !== 0) {
    log("Skipping non-follow key:", k);
    return;
  }
  if (typeof raw !== "string") {
    log("Empty value for", k);
    return;
  }
  try {
    var value = JSON.parse(raw);
    var switchIdStr = value && value.switch_id ? String(value.switch_id) : null;
    var autoOff = value && typeof value.auto_off === "number" ? value.auto_off : 0;
    var illumMin = value && typeof value.illuminance_min === "number" ? value.illuminance_min : null;
    var illumMax = value && typeof value.illuminance_max === "number" ? value.illuminance_max : null;
    var nextSwitchStr = value && value.next_switch ? String(value.next_switch) : null;
    var nextIdx = parseSwitchIndex(nextSwitchStr);
    var mac = normalizeMac(k.substr(CONFIG.kvsPrefix.length));
    var idx = parseSwitchIndex(switchIdStr);

    if (mac && idx !== null) {
      newMap[mac] = {
        switchIdStr: switchIdStr,
        switchIndex: idx,
        autoOff: autoOff,
        illuminanceMin: illumMin,
        illuminanceMax: illumMax,
        nextSwitchIdStr: nextSwitchStr,
        nextSwitchIndex: (typeof nextIdx === "number" ? nextIdx : null)
      };
    } else {
      log("Ignoring invalid follow entry:", k, raw);
    }
  } catch (e) {
    log("JSON parse error for", k, e);
  }
}

// Monotonic milliseconds. Date.now() can jump when SNTP syncs right after boot;
// Shelly.getUptimeMs() does not. Whether firmware 1.7.5 / 2.2.2 have it is not
// measured, hence the typeof check and the Date.now() fallback.
function nowMs() {
  if (typeof Shelly.getUptimeMs === "function") return Shelly.getUptimeMs();
  return Date.now();
}

function onRetryTimer() {
  STATE.retryTimer = 0;
  try {
    requestReload();
  } catch (e) {
    log("reload retry error:", e);
  }
}

// No good map yet and the load failed: try again a few times rather than wait
// for an unrelated KVS write. An unrelated reload meanwhile also counts.
function scheduleRetry() {
  if (STATE.retryTimer) return;
  if (STATE.retries >= CONFIG.retries) {
    log("reload: giving up after", STATE.retries, "retries, no follow list loaded");
    return;
  }
  STATE.retries++;
  log("reload: retry", STATE.retries, "of", CONFIG.retries, "in", CONFIG.retryMs, "ms");
  STATE.retryTimer = Timer.set(CONFIG.retryMs, false, onRetryTimer);
}

// Ends a reload. newMap is null when it failed: the old map is kept (never
// replaced by an empty one because of a transient error).
function finishLoad(newMap) {
  STATE.loading = false;
  if (!newMap && !STATE.haveMap) scheduleRetry();
  if (newMap) {
    STATE.haveMap = true;
    STATE.retries = 0;
    setFollows(newMap);
    log("reload:", Object.keys(newMap).length, "follows");
  }
  if (!STATE.loaded) {
    STATE.loaded = true;
    onFirstLoad();
  }
  if (STATE.loadAgain) {
    STATE.loadAgain = false;
    requestReload();
  }
}

// One page of KVS.GetMany. Pages are partial (1.7.5: 23 items for 26 matches).
// 1.7.5: "total" is the size of the whole store and offset indexes the store;
// the empty page ends the list. 2.2.2: "total" is the match count, offset indexes
// the matches and offset >= total is an error (-103), not an empty page.
function onGetMany(newMap, offset, pages, gen, resp, errCode, errMsg) {
  if (gen !== STATE.loadGen) return;
  try {
    if (errCode) {
      if (pages > 0) {
        // 2.2.2 answers -103 for an offset past the last match instead of an empty page
        log("reload: page", pages, "error", errCode, "- end of list");
        finishLoad(newMap);
        return;
      }
      log("reload error:", errCode, errMsg);
      finishLoad(null);
      return;
    }
    if (!resp || !Array.isArray(resp.items)) {
      log("reload: unexpected KVS.GetMany response");
      finishLoad(null);
      return;
    }
    var items = resp.items;
    if (items.length === 0) {
      finishLoad(newMap);
      return;
    }
    for (var i = 0; i < items.length; i++) {
      parseFollowEntry(newMap, String(items[i].key), items[i].value);
    }
    if (pages + 1 >= CONFIG.maxPages) {
      log("WARNING: reload stopped at", CONFIG.maxPages, "pages, list may be incomplete");
      finishLoad(newMap);
      return;
    }
    var next = offset + items.length;
    // total is the match count on 2.2.2 (exact end) but the store size on 1.7.5
    // (next can only reach it past the end of the store). Otherwise the empty page ends.
    if (typeof resp.total === "number" && next >= resp.total) {
      finishLoad(newMap);
      return;
    }
    loadPage(newMap, next, pages + 1, gen);
  } catch (e) {
    log("reload error:", e);
    finishLoad(null);
  }
}

function loadPage(newMap, offset, pages, gen) {
  Shelly.call("KVS.GetMany", { match: CONFIG.kvsPrefix + "*", offset: offset }, onGetMany.bind(null, newMap, offset, pages, gen));
}

// Reload every follow from KVS: one request (plus the empty last page), at most
// one in flight and one more pending, whatever the number of KVS writes.
function requestReload() {
  var now = nowMs();
  if (STATE.loading && now - STATE.loadStartedAt < CONFIG.loadStaleMs) {
    STATE.loadAgain = true;
    return;
  }
  STATE.loading = true;
  STATE.loadStartedAt = now;
  STATE.loadGen++;
  loadPage({}, 0, 0, STATE.loadGen);
}

// Any KVS write on the device (a key we do not follow included) is announced as
// a "sys" status delta with kvs_rev; no "kvs" event exists (#984).
function onStatus(status) {
  try {
    if (status && status.component === "sys" && status.delta && "kvs_rev" in status.delta) {
      requestReload();
    }
  } catch (e) {
    log("status handler error:", e);
  }
}

function onNextSwitchSetResponse(follow, r2, e2) {
  if (e2) log("Next Switch.Set on error", follow.nextSwitchIndex, e2);
  else log("Auto-next: turned on", follow.nextSwitchIdStr, "from", follow.switchIdStr);
}

function onAutoOffSwitchSetResponse(switchIndex, follow, r, e) {
  if (e) log("Switch.Set off error", switchIndex, e);
  else log("Auto-off switch", switchIndex);
  var hasNext = follow && typeof follow.nextSwitchIndex === "number";
  if (hasNext) {
    queueTask(function() {
      Shelly.call("Switch.Set", { id: follow.nextSwitchIndex, on: true }, onNextSwitchSetResponse.bind(null, follow));
    });
  }
}

function onAutoOffTimerFired(switchIndex, follow) {
  STATE.offTimers[switchIndex] = 0;
  queueTask(function() {
    Shelly.call("Switch.Set", { id: switchIndex, on: false }, onAutoOffSwitchSetResponse.bind(null, switchIndex, follow));
  });
}

function ensureAutoOffTimer(switchIndex, seconds, follow) {
  var prev = STATE.offTimers[switchIndex];
  if (prev) {
    Timer.clear(prev);
    STATE.offTimers[switchIndex] = 0;
  }
  if (!seconds || seconds <= 0) return;
  var ms = Math.floor(seconds * 1000);
  var tid = Timer.set(ms, false, onAutoOffTimerFired.bind(null, switchIndex, follow));
  STATE.offTimers[switchIndex] = tid;
}

function handleBluEvent(topic, message) {
  var data = null;
  try {
    data = JSON.parse(message);
  } catch (e) {
    log("Invalid JSON on", topic, "payload:", message, "err:", e);
    return;
  }
  var mac = normalizeMac(data && data.address);
  if (!mac) return;

  var follows = getFollows();
  var follow = follows[mac];
  if (!follow) return;

  // Only act on motion == 1 events
  var motion = data && data.motion;
  if (!(motion === 1 || motion === "1")) return;

  log("Motion detected for", mac, "illuminance", data.illuminance, "min", follow.illuminanceMin, "max", follow.illuminanceMax);

  var idx = follow.switchIndex;

  // Illuminance bounds only decide whether to turn the light ON (plain lux numbers;
  // percentages are resolved by the daemon). While our own auto-off timer is pending the
  // light is on because of us, and the sensor then sees the light itself (#849): motion
  // must keep extending the delay regardless of the bounds.
  var illum = (data && typeof data.illuminance === "number") ? data.illuminance : null;
  var lightOnByUs = !!STATE.offTimers[idx];
  if (!lightOnByUs && (follow.illuminanceMin !== null || follow.illuminanceMax !== null)) {
    if (illum === null) {
      log("Ignoring: no illuminance in event for bounds check", mac);
      return;
    }
    if (follow.illuminanceMin !== null && illum <= follow.illuminanceMin) {
      log("Illuminance", illum, "too low (<=", follow.illuminanceMin, ") for", mac);
      return;
    }
    if (follow.illuminanceMax !== null && illum >= follow.illuminanceMax) {
      log("Illuminance", illum, "too high (>=", follow.illuminanceMax, ") for", mac);
      return;
    }
  }
  log("Illuminance ok for", mac, "illuminance", illum, "lightOnByUs", lightOnByUs);

  queueTask(function() {
    Shelly.call("Switch.Set", { id: idx, on: true }, onSwitchSetOnResponse.bind(null, idx, follow, mac));
  });
  ensureAutoOffTimer(idx, follow.autoOff, follow);
}

function onSwitchSetOnResponse(idx, follow, mac, resp, err) {
  if (err) log("Switch.Set on error", idx, err);
  else log("Turned on", follow.switchIdStr, "for", mac, "auto_off=", follow.autoOff, "s");
}

// #480 part 4: an uncaught throw inside an MQTT.subscribe callback kills the
// whole script (verified live on mezzanine). Wrapped in place -- same
// function, no new call frame.
function onMqttMessage(t, m, r) {
  try {
    if (nowMs() < STATE.replayUntil) {
      // before JSON.parse: a replayed message costs nothing, followed or not
      STATE.replayDropped++;
      return;
    }
    if (STATE.replayDropped) {
      log("ignored", STATE.replayDropped, "replayed msgs");
      STATE.replayDropped = 0;
    }
    handleBluEvent(t, m);
  } catch (e) {
    log("mqtt handler error:", e);
  }
}

function openReplayWindow() {
  STATE.replayUntil = nowMs() + CONFIG.replayMs;
}

// Runs at every MQTT (re)connect: the broker replays the retained messages again
// (inferred, design Q6, not measured).
function onMqttConnect() {
  try {
    openReplayWindow();
    log("MQTT connected: ignoring replay for", CONFIG.replayMs, "ms");
  } catch (e) {
    log("mqtt connect handler error:", e);
  }
}

// Queued (not called from the RPC callback) to keep the stack shallow. Runs
// once, after the first load, so the follow map is complete when messages
// arrive and nothing has to be deferred. If MQTT is not connected yet the
// connect handler opens the window; without setConnectHandler (not measured on
// every firmware) the window opens at the subscribe whatever the state, which
// is the best that can be done without polling. MQTT.subscribe stays the last statement.
function subscribeTask() {
  var topic = CONFIG.topicPrefix + "/#";
  log("Subscribing to", topic);
  if (MQTT.isConnected() || typeof MQTT.setConnectHandler !== "function") openReplayWindow();
  MQTT.subscribe(topic, onMqttMessage);
}

function onFirstLoad() {
  queueTask(subscribeTask);
}

function cancelAllTimers() {
  for (var switchIndex in STATE.offTimers) {
    var timerId = STATE.offTimers[switchIndex];
    if (timerId) {
      Timer.clear(timerId);
      STATE.offTimers[switchIndex] = 0;
      log("Cancelled auto-off timer for switch", switchIndex, "due to manual operation");
    }
  }
}

function onEventData(eventData) {
  log("Handling event: ", eventData);
  try {
    if (eventData && eventData.info) {
      if (eventData.info.event === CONFIG.eventName) {
        handleBluEvent(eventData.info.address, eventData.info.data);
      } else if (eventData.info.event === "remote-input-event") {
        log("Remote input event detected (cancelAllTimers)");
        cancelAllTimers();
      } else if (eventData.info.component && eventData.info.component.indexOf("input:") === 0) {
        log("Local input event detected (cancelAllTimers)");
        cancelAllTimers();
      }
    }
  } catch (e) {
    log("Error handling event: ", e);
  }
}

function subscribeEvent() {
  Shelly.addEventHandler(onEventData);
}

// Init. The status handler is registered before the first reload, so a KVS
// write cannot fall between the reload's read and the registration.
log("Script starting...");
Shelly.addStatusHandler(onStatus);
subscribeEvent();
if (typeof MQTT.setConnectHandler === "function") MQTT.setConnectHandler(onMqttConnect);
requestReload();
