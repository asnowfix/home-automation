# Progress: #984 / #985 (design docs/design/984-985-blu-reload.md)

- Read design, three scripts, emulator (pkg/shelly/script/run.go, device_state.go), existing blu tests.
- Plan: emulator first (addStatusHandler + StatusInjector, WriteKVSExternal/DeleteKVSExternal, CallCount, List ignores prefix and honours match, GetMany paged with total = store size), then scripts, then tests.
- Emulator done (pkg/shelly/script): addStatusHandler + StatusInjector, WriteKVSExternal/DeleteKVSExternal, CallCount, KVSPageSize (default 23), KVS.List ignores prefix and honours match, KVS.GetMany paged with total = store size. Existing pkg tests pass.
- Scripts done: blu-listener (swap reload, subscribe after first load, replay window 7500 ms = ~3x measured 2527 ms burst), blu-publisher, status-listener (reload only; startup ordering left, out of scope).
- Decision: GetMany paging ends only on an empty page (total is the store size), so a reload costs 2 calls with a non-empty result; the design's "one GetMany" is wrong by one. Items must be an array; any other shape is treated as an error (keeps the old map, so the publisher never falls into publish-all on a surprise).
- Listener tests L1..L6 written (blu_reload_test.go); pass x3.
- Publisher tests (add, remove, failed reload keeps map) and status-listener tests (new package internal/shelly/scripts/status) written.
- Verified every new test FAILS with the three scripts restored from 55c6e53b (new emulator kept; the tests cannot compile on the old emulator) and passes on the branch.
- Design doc section 17 records the deviations and resource counts. Convention edits of section 12 not done (CLAUDE.md is the owner's).
- Next: full make test.
- Full run: `make test` (default TESTFLAGS=-race) cannot run on this machine: ThreadSanitizer "unsupported VMA range" fails ~20 packages in 0.01s each, unrelated to this change. `make test TESTFLAGS=` passed (exit 0, 77 packages ok, 71 s wall clock).
- Review round 1: emulator gained MQTT.setConnectHandler + SetMQTTConnected/ConnectInjector, Shelly.getUptimeMs, FailNextCalls, and GetMany offset over the whole store. Scripts: connect-handler replay window (no polling), first-load retry timer (5 x 5 s), nowMs() (uptime), maxPages 40 with warning, subscribeKvsEvents renamed subscribeEvent. New tests (connect/reconnect replay, first-load retry for listener and publisher) and the paged test fail on 93625632's scripts; startup-backlog test now samples through the burst and asserts the first load completed.
- Gen3 2.2.2 blocker: GetMany total = match count, offset over matches, offset >= total is -103. Loader now ends on empty page or offset+items >= total, and treats a page>0 error as end of list. Emulator: DeviceState.KVSMatchOffsets. add/change/remove/unrelated/paged (listener) and add/remove (publisher) now run under both firmwares; every 2.2.2 subtest except listener "remove" (zero matches, unmeasured) fails on 214fe41b's scripts.
