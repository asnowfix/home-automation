// Shelly Script: Device Status Listener
// - Subscribes to MQTT topics "+/events/rpc" and follows remote device switch status
// - Keeps only events whose device is followed via KVS keys: follow/status/<DEVICE_ID>
//   Value must be a JSON string with follow_mode controlling behavior
// - Two follow modes:
//   1. "activation-only": Turns on when followed device activates, uses auto_off timer, ignores deactivation
//      (Similar to BLU motion sensor behavior)
//   2. "full": Mirrors both activation and deactivation of the followed device (default)
// - Action is inferred from follow_id type:
//   - switch:X -> mirrors the switch state (set action) or activation-only
//   - input:X -> toggles on button release (toggle action)

/**
 * The KVS value `follow/status/<DEVICE_ID>` must be a JSON string:
 * @typedef {Object} FollowConfig
 * @property {string} switch_id - Local switch ID to control, e.g. "switch:0"
 * @property {string} [follow_id="switch:0"] - Remote input to monitor: "switch:0" (mirror) or "input:0" (toggle)
 * @property {string} [follow_mode="full"] - Follow mode: "activation-only" or "full"
 * @property {number} [auto_off=0] - Seconds before auto turn off (only for activation-only mode, 0 to disable)
 * @example
 * {"switch_id":"switch:0", "follow_id":"switch:0"} // Full mirror mode (default)
 * @example
 * {"switch_id":"switch:0", "follow_id":"switch:0", "follow_mode":"activation-only", "auto_off":300} // Activation-only with 5min timeout
 * @example
 * {"switch_id":"switch:1", "follow_id":"input:0"} // Toggle on button release
 */

var CONFIG = {
  script: "[status-listener] ",
  topicFilter: "+/events/rpc", // wildcard per remote device
  kvsPrefix: "follow/status/",
  log: true,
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
  // In-memory cache of follows loaded from KVS by requestReload()
  // KVS keys are set externally via "myhome ctl follow shelly" command
  // Each followed device has its own KVS key: follow/status/<device-id>
  follows: {},
  
  // switchIndex => timerId for activation-only mode auto-off timers
  offTimers: {},
  // Reload state (see requestReload). follows is only ever replaced by a
  // complete new map in one assignment.
  loading: false,
  loadAgain: false,
  loadStartedAt: 0,
  loadGen: 0,
  haveMap: false, // a reload has succeeded at least once
  retries: 0,
  retryTimer: 0
};

function getFollows() {
  return STATE.follows;
}

function setFollows(map) {
  STATE.follows = map || {};
}

/**
 * In-memory follows cache populated from KVS
 * Stores a map of followed devices and local action info.
 *
 * @typedef {Object.<string, FollowEntry>} FollowsMap
 * @typedef {Object} FollowEntry
 * @property {string} switchIdStr  // e.g. "switch:0"
 * @property {number} switchIndex  // numeric index parsed from switchIdStr
 * @property {string} followId     // e.g. "switch:0" or "input:0" on remote device
 * @property {"switch"|"input"} inputType // inferred from followId
 * @property {number} inputIndex   // numeric index parsed from followId
 * @property {"set"|"toggle"} action     // inferred action based on inputType
 * @property {"activation-only"|"full"} followMode // follow mode
 * @property {number} autoOff       // seconds to auto-off (activation-only mode only)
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
      if (e && false) {}
    }
    if (i + 1 < arguments.length) s += " ";
  }
  print(CONFIG.script, s);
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

function parseInputId(inputIdStr) {
  if (typeof inputIdStr !== "string") return null;
  var parts = inputIdStr.split(":");
  if (parts.length !== 2) return null;
  var type = parts[0];
  var n = Number(parts[1]);
  if (isNaN(n)) return null;
  if (type !== "switch" && type !== "input") return null;
  return { type: type, index: n, id: inputIdStr };
}

function normalizeId(s) {
  if (!s) return "";
  return String(s).toLowerCase();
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
    var followIdStr = value && value.follow_id ? String(value.follow_id) : "switch:0";
    var followMode = value && value.follow_mode ? String(value.follow_mode) : "full";
    var autoOff = value && typeof value.auto_off === "number" ? value.auto_off : 0;
    
    var devId = k.substr(CONFIG.kvsPrefix.length);
    devId = normalizeId(devId);
    var switchIdx = parseSwitchIndex(switchIdStr);
    var inputInfo = parseInputId(followIdStr);
    
    if (devId && switchIdx !== null && inputInfo) {
      // Infer action from input type: switch -> set, input -> toggle
      var action = inputInfo.type === "switch" ? "set" : "toggle";
      newMap[devId] = {
        switchIdStr: switchIdStr,
        switchIndex: switchIdx,
        followId: followIdStr,
        inputType: inputInfo.type,
        inputIndex: inputInfo.index,
        action: action,
        followMode: followMode,
        autoOff: autoOff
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

// Ends a reload. newMap is null when it failed: the old map is kept.
function finishLoad(newMap) {
  STATE.loading = false;
  if (!newMap && !STATE.haveMap) scheduleRetry();
  if (newMap) {
    STATE.haveMap = true;
    STATE.retries = 0;
    setFollows(newMap);
    log("reload:", Object.keys(newMap).length, "follows");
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

function onAutoOffTimerFired(switchIndex) {
  Shelly.call("Switch.Set", { id: switchIndex, on: false }, function(r, e) {
    if (e) log("Switch.Set off error", switchIndex, e);
    else log("Auto-off switch", switchIndex);
  });
  STATE.offTimers[switchIndex] = 0;
}

function ensureAutoOffTimer(switchIndex, seconds) {
  // Cancel previous timer, set new one if seconds>0
  var prev = STATE.offTimers[switchIndex];
  if (prev) {
    Timer.clear(prev);
    STATE.offTimers[switchIndex] = 0;
    log("Cancelled previous auto-off timer for switch", switchIndex, "- resetting to", seconds, "seconds");
  }
  if (!seconds || seconds <= 0) return;
  var ms = Math.floor(seconds * 1000);
  var tid = Timer.set(ms, false, onAutoOffTimerFired.bind(null, switchIndex));
  STATE.offTimers[switchIndex] = tid;
  log("Set auto-off timer for switch", switchIndex, "to", seconds, "seconds");
}

function cancelAllTimers() {
  // Cancel all ongoing auto-off timers when manual operation is detected
  for (var switchIndex in STATE.offTimers) {
    var timerId = STATE.offTimers[switchIndex];
    if (timerId) {
      Timer.clear(timerId);
      STATE.offTimers[switchIndex] = 0;
      log("Cancelled auto-off timer for switch", switchIndex, "due to manual operation");
    }
  }
}

function handleStatusEvent(topic, message) {
  var msg = null;
  try {
    msg = JSON.parse(message);
  } catch (e) {
    log("Invalid JSON on", topic, "payload:", message, "err:", e);
    return;
  }

  if (!msg || (msg.method !== "NotifyStatus" && msg.method !== "NotifyEvent")) {
    log("Ignoring non-NotifyStatus/NotifyEvent message", msg ? msg.method : "null", "from topic", topic);
    return;
  }
  
  var src = normalizeId(msg.src);
  if (!src) {
    log("No valid src in message", msg);
    return;
  }

  //log("Checking follows for device", src, "available follows:", Object.keys(getFollows()));
  var follows = getFollows();
  var follow = follows[src];
  if (!follow) {
    //log("Device not followed", src);
    return;
  }

  log("Got message from a device we are following", src, follow, msg);

  // Handle NotifyEvent messages (single_push events treated as input:0 state false)
  if (msg.method === "NotifyEvent") {
    var events = msg.params && msg.params.events;
    if (!events || !Array.isArray(events)) {
      log("No events array in NotifyEvent message", msg);
      return;
    }
    
    // Look for single_push events on the followed input component
    var relevantEvent = null;
    for (var i = 0; i < events.length; i++) {
      var evt = events[i];
      if (evt.component === follow.followId && evt.event === "single_push") {
        relevantEvent = evt;
        break;
      }
    }
    
    if (!relevantEvent) {
      log("No relevant single_push event found for", follow.followId, "in events:", events);
      return;
    }
    
    // Only handle input types for single_push events (buttons)
    if (follow.inputType !== "input") {
      log("Ignoring single_push event for non-input type:", follow.inputType);
      return;
    }
    
    // Treat single_push as equivalent to input:0 state false (button release)
    log("Processing single_push event as button release for", follow.followId);
    var idx = follow.switchIndex;
    
    Shelly.emitEvent("remote-input-event", {
      "src": src,
      "component": follow.switchIdStr,
    });

    if (follow.action === "toggle") {
      log("Attempting to toggle switch", follow.switchIdStr, "index", idx, "triggered by single_push on", follow.followId);
      Shelly.call("Switch.Toggle", { id: idx }, function (resp, err) {
        if (err) {
          log("Switch.Toggle error for", follow.switchIdStr, "index", idx, "error:", err);
        } else {
          log("Switch.Toggle success for", follow.switchIdStr, "index", idx, "response:", resp);
          log("Toggled", src, "=>", follow.switchIdStr, "(single_push event)");
        }
      });
    }
    return;
  }

  var params = msg.params || {};
  var idx = follow.switchIndex;
  
  // Infer action from input type: switch -> set, input -> toggle
  var inferredAction = follow.inputType === "switch" ? "set" : "toggle";
  
  if (inferredAction === "toggle") {
    var inputComponent = params[follow.followId];
    if (!inputComponent) {
      log("No data for toggle input", src, follow.followId);
      return;
    }
    
    var triggerState = null;
    var shouldTrigger = false;
    
    if (follow.inputType === "switch") {
      // For switches/relays: mirror the state (toggle when switch changes to ON)
      if (typeof inputComponent.output === "boolean") {
        triggerState = inputComponent.output;
        shouldTrigger = (triggerState === true);
        log("Switch input detected:", follow.followId, "output:", triggerState, "will trigger:", shouldTrigger);
      }
    } else if (follow.inputType === "input") {
      // For buttons/inputs: toggle on button release (state: false)
      if (typeof inputComponent.state === "boolean") {
        triggerState = inputComponent.state;
        shouldTrigger = (triggerState === false);
        log("Button input detected:", follow.followId, "state:", triggerState, "will trigger:", shouldTrigger);
      }
    }
    
    if (!shouldTrigger) {
      log("Ignoring toggle trigger", src, follow.followId, "type:", follow.inputType, "state:", triggerState);
      return;
    }
    
    var triggerReason = follow.inputType === "switch" ? "switch ON" : "button release";
    log("Attempting to toggle switch", follow.switchIdStr, "index", idx, "triggered by", follow.followId, triggerReason);
    Shelly.call("Switch.Toggle", { id: idx }, function (resp, err) {
      if (err) {
        log("Switch.Toggle error for", follow.switchIdStr, "index", idx, "error:", err);
      } else {
        log("Switch.Toggle success for", follow.switchIdStr, "index", idx, "response:", resp);
        log("Toggled", src, "=>", follow.switchIdStr, "(" + triggerReason + ")");
      }
    });
    return;
  }
  
  // Action is "set" (inferred from switch input type) - mirror the input status
  var inputComponent = params[follow.followId];
  if (!inputComponent) {
    log("No data for the specified input", src, follow.followId);
    return;
  }
  
  var desired = null;
  if (follow.inputType === "switch") {
    if (typeof inputComponent.output === "boolean") {
      desired = inputComponent.output;
    }
  } else if (follow.inputType === "input") {
    if (typeof inputComponent.state === "boolean") {
      desired = inputComponent.state;
    }
  }
  
  if (desired === null) {
    log("No valid status found for", src, follow.inputId);
    return;
  }

  // Handle follow modes
  if (follow.followMode === "activation-only") {
    // Activation-only mode: only follow ON events, use auto-off timer
    if (desired === true) {
      log("Activation-only mode: turning on", follow.switchIdStr, "for", src, "auto_off=", follow.autoOff, "s");
      Shelly.call("Switch.Set", { id: idx, on: true }, function (resp, err) {
        if (err) log("Switch.Set on error", idx, err);
        else log("Turned on", follow.switchIdStr, "for", src, "(activation-only mode)");
      });
      ensureAutoOffTimer(idx, follow.autoOff);
    } else {
      log("Activation-only mode: ignoring OFF event from", src);
    }
  } else {
    // Full mode (default): mirror both ON and OFF events
    log("Full mode: mirroring state", desired, "from", src, "to", follow.switchIdStr);
    Shelly.call("Switch.Set", { id: idx, on: desired }, function (resp, err) {
      if (err) log("Switch.Set error", idx, err);
      else log("Mirrored", src, follow.inputId, "=>", follow.switchIdStr, "on=", desired);
    });
    // Cancel any auto-off timer when in full mode (shouldn't exist, but be safe)
    var prev = STATE.offTimers[idx];
    if (prev) {
      Timer.clear(prev);
      STATE.offTimers[idx] = 0;
    }
  }
}

function subscribeMqtt() {
  var topic = CONFIG.topicFilter;
  MQTT.subscribe(topic, function (t, m, r) {
    handleStatusEvent(t, m);
  });
  log("Subscribed to", topic);
}

function subscribeEvent() {
  Shelly.addEventHandler(function (eventData) {
    try {
      if (eventData && eventData.info && eventData.info.event === "remote-input-event") {
        log("Remote input event detected (cancelAllTimers)");
        cancelAllTimers();
      } else if (eventData && eventData.info && eventData.info.component && eventData.info.component.indexOf("input:") === 0) {
        log("Local input event detected (cancelAllTimers)");
        cancelAllTimers();
      } else if (eventData && eventData.info && eventData.info.event === "script_stop") {
        log("Script stopping");
      }
    } catch (e) {
      log("Error handling event:", e);
    }
  });
}

// Init. The status handler is registered before the first reload, so a KVS
// write cannot fall between the reload's read and the registration.
log("Script starting...");
Shelly.addStatusHandler(onStatus);
requestReload();
subscribeMqtt();
subscribeEvent();
