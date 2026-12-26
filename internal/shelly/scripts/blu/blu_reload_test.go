package blu

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
)

// These tests cover #984 (a follow added, changed or removed in KVS takes
// effect without a restart) and #985 (a bounded startup, and retained messages
// replayed at subscribe time do not switch a light on). Every reload here is
// driven the way a device signals it: DeviceState.WriteKVSExternal and
// DeleteKVSExternal send the one {component:"sys", delta:{kvs_rev:N}} status
// notification a KVS write produces (measured on a Plus1, firmware 1.7.5).
// No "kvs" event exists on the device, so none is injected.

const bluTopicFilter = "shelly-blu/events/#"

// eachFirmware runs a test under both KVS.GetMany behaviours measured on
// devices: Plus1 1.7.5 (total = store size, offset over the store, the empty
// page ends the list) and Gen3 2.2.2 (total = match count, offset over the
// matches, offset >= total is error -103).
func eachFirmware(t *testing.T, fn func(t *testing.T, fw222 bool)) {
	t.Helper()
	t.Run("plus1-1.7.5", func(t *testing.T) { fn(t, false) })
	t.Run("gen3-2.2.2", func(t *testing.T) { fn(t, true) })
}

// waitReloaded waits for a reload started after `before` GetMany calls to be
// over. The emulator runs callbacks synchronously, so once the call is counted
// and a probe answers, STATE.loading says whether the whole paging ended.
func waitReloaded(t *testing.T, state *script.DeviceState, before int) {
	t.Helper()
	waitCalls(t, state, "kvs.getmany", before+1)
	if got := probeScript(t, state, "STATE.loading"); got != "false" {
		t.Fatalf("reload still running (STATE.loading = %s)", got)
	}
}

var probeSeq atomic.Int64

// probeScript evaluates a JS expression in the running script's global scope
// and returns its JSON, through the same ScheduleEvalInjector a device's
// Script.Eval is emulated with. Wrapped in try/catch as the skill requires.
func probeScript(t *testing.T, state *script.DeviceState, expr string) string {
	t.Helper()
	key := fmt.Sprintf("probe-%d", probeSeq.Add(1))
	code := `(function(){try{Script.storage.setItem("` + key + `",JSON.stringify(` + expr + `))}catch(e){Script.storage.setItem("` + key + `","ERR:"+e)}})()`
	req, _ := json.Marshal(map[string]string{"code": code})
	state.ScheduleEvalInjector <- req
	var got string
	if !waitFor(3*time.Second, 5*time.Millisecond, func() bool {
		v, ok := state.StorageValue(key)
		if ok {
			got = fmt.Sprint(v)
		}
		return ok
	}) {
		t.Fatalf("probe %q never answered", expr)
	}
	return got
}

// withReplayMs shortens the replay window so tests do not wait seconds.
func withReplayMs(t *testing.T, buf []byte, ms int) []byte {
	t.Helper()
	src := string(buf)
	const orig = "replayMs: 7500,"
	if !strings.Contains(src, orig) {
		return buf // a script without a replay window: the test then judges its behaviour as is
	}
	return []byte(strings.Replace(src, orig, fmt.Sprintf("replayMs: %d,", ms), 1))
}

func waitCalls(t *testing.T, state *script.DeviceState, method string, n int) {
	t.Helper()
	if !waitFor(5*time.Second, 5*time.Millisecond, func() bool { return state.CallCount(method) >= n }) {
		t.Fatalf("%s called %d times, want at least %d", method, state.CallCount(method), n)
	}
}

func bluContext(t *testing.T, mc mqtt.Client, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mc), d)
}

func followJSON(t *testing.T, switchID string, illumMax interface{}) string {
	t.Helper()
	cfg := map[string]interface{}{"switch_id": switchID, "auto_off": 0}
	if illumMax != nil {
		cfg["illuminance_max"] = illumMax
	}
	v, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(v)
}

// switchStaysOff reports true when the switch is still off after d.
func switchStaysOff(state *script.DeviceState, d time.Duration) bool {
	return !waitFor(d, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") })
}

// TestBluListener_KVSReloadAddsFollow (#984): a follow written to KVS while the
// script runs becomes active, with no "kvs" event.
func TestBluListener_KVSReloadAddsFollow(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		buf := readBluListenerScript(t)
		state := newBluListenerState(map[string]interface{}{})
		state.KVSMatchOffsets = fw222
		ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
		defer cancel()
		done := runBluListener(ctx, t, buf, state)
		defer func() { cancel(); <-done }()

		const mac = "ff:ee:dd:cc:bb:aa"
		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		if !switchStaysOff(state, 300*time.Millisecond) {
			t.Fatal("switch turned on for a MAC that is not followed yet")
		}

		before := state.CallCount("kvs.getmany")
		state.WriteKVSExternal("follow/shelly-blu/"+mac, followJSON(t, "switch:0", nil))
		waitReloaded(t, state, before)

		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
			t.Fatal("switch:0 not turned on after the kvs_rev reload added the follow")
		}
	})
}

// TestBluListener_KVSReloadChangesThreshold (#984, the owner's case): raising
// illuminance_max from 20 to 35 lets a 30 lux motion turn the light on.
func TestBluListener_KVSReloadChangesThreshold(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		buf := readBluListenerScript(t)
		const mac = "aa:bb:cc:dd:ee:20"
		state := newBluListenerState(map[string]interface{}{
			"follow/shelly-blu/" + mac: followJSON(t, "switch:0", 20),
		})
		state.KVSMatchOffsets = fw222
		ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
		defer cancel()
		done := runBluListener(ctx, t, buf, state)
		defer func() { cancel(); <-done }()

		injectBluEvent(t, state.EventInjector, mac, 30, 1)
		if !switchStaysOff(state, 400*time.Millisecond) {
			t.Fatal("30 lux is above illuminance_max=20: the switch must stay off")
		}

		before := state.CallCount("kvs.getmany")
		state.WriteKVSExternal("follow/shelly-blu/"+mac, followJSON(t, "switch:0", 35))
		waitReloaded(t, state, before)

		injectBluEvent(t, state.EventInjector, mac, 30, 1)
		if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
			t.Fatal("30 lux is below the new illuminance_max=35: the switch must turn on")
		}
	})
}

// TestBluListener_KVSReloadRemovesFollow (#984): a deleted follow stops acting.
func TestBluListener_KVSReloadRemovesFollow(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		buf := readBluListenerScript(t)
		const mac = "aa:bb:cc:dd:ee:30"
		state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))
		state.KVSMatchOffsets = fw222
		ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
		defer cancel()
		done := runBluListener(ctx, t, buf, state)
		defer func() { cancel(); <-done }()

		before := state.CallCount("kvs.getmany")
		state.DeleteKVSExternal("follow/shelly-blu/" + mac)
		waitReloaded(t, state, before)

		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		if !switchStaysOff(state, 500*time.Millisecond) {
			t.Fatal("switch turned on for a follow that was deleted from KVS")
		}
	})
}

// TestBluListener_UnrelatedKVSWriteIsCheap (#984): every KVS write on the device
// announces a kvs_rev, ours or not. It must cost one reload (the page and the
// empty page that ends it), never a KVS.List/KVS.Get chain, and leave the
// follow working.
func TestBluListener_UnrelatedKVSWriteIsCheap(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		buf := readBluListenerScript(t)
		const mac = "aa:bb:cc:dd:ee:40"
		kvs := bluFollowKVS(mac, "switch:0", 0)
		kvs["script/blu-listener"] = "0123456789abcdef"
		state := newBluListenerState(kvs)
		state.KVSMatchOffsets = fw222
		ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
		defer cancel()
		done := runBluListener(ctx, t, buf, state)
		defer func() { cancel(); <-done }()

		many := state.CallCount("kvs.getmany")
		state.WriteKVSExternal("script/blu-listener", "fedcba9876543210")
		waitReloaded(t, state, many)
		time.Sleep(300 * time.Millisecond)

		// 2.2.2: total = 1 match ends the list after one call. 1.7.5: total is the
		// store size (2), so the empty page is needed.
		want := 2
		if fw222 {
			want = 1
		}
		if got := state.CallCount("kvs.getmany") - many; got != want {
			t.Errorf("an unrelated KVS write cost %d KVS.GetMany calls, want %d", got, want)
		}
		if n := state.CallCount("kvs.get") + state.CallCount("kvs.list"); n != 0 {
			t.Errorf("reload used KVS.Get/KVS.List %d times, want 0", n)
		}
		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
			t.Fatal("follow stopped working after an unrelated reload")
		}
	})
}

// TestBluListener_PagedReload (#984, measured 1.7.5): KVS.GetMany results are
// paged and "total" is the size of the whole store. With a page of 2 and 5
// follow entries, all 5 must be loaded.
func TestBluListener_PagedReload(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		buf := readBluListenerScript(t)
		kvs := map[string]interface{}{}
		macs := []string{"aa:00:00:00:00:01", "aa:00:00:00:00:02", "aa:00:00:00:00:03", "aa:00:00:00:00:04", "aa:00:00:00:00:05"}
		for _, m := range macs {
			kvs["follow/shelly-blu/"+m] = followJSON(t, "switch:0", nil)
		}
		// Keys that sort before the follows and others after them. total counts all of
		// them, matches do not, and "offset" indexes the whole store, so paging from
		// offset+len(items) re-reads entries before it reaches the end.
		for i := 0; i < 20; i++ {
			kvs[fmt.Sprintf("a-other/%02d", i)] = "x"
		}
		for i := 0; i < 5; i++ {
			kvs[fmt.Sprintf("script/other/%d", i)] = "x"
		}
		state := newBluListenerState(kvs)
		state.KVSPageSize = 2
		state.KVSMatchOffsets = fw222
		ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
		defer cancel()
		done := runBluListener(ctx, t, buf, state)
		defer func() { cancel(); <-done }()

		if got := probeScript(t, state, "Object.keys(STATE.follows).length"); got != "5" {
			t.Fatalf("loaded %s follows, want 5", got)
		}
	})
}

// bluBroker is a MockClient that behaves like a broker in the ways #985 needs:
// at subscribe time it replays retained messages (one burst, as measured on a
// Plus1: first message 236 ms, last 2527 ms after the subscribe), under the
// filter key because MockClient matches topics exactly and the emulator passes
// the subscription's filter as the callback topic. It records, at subscribe
// time, how many KVS.GetMany calls the script had made.
type bluBroker struct {
	*mqtt.MockClient
	state    *script.DeviceState
	retained [][]byte
	// manualReplay: do not replay at subscribe, the test calls replay() itself
	// (a replay at connect, or at a reconnect).
	manualReplay bool

	mu                 sync.Mutex
	subscribed         bool
	getManyAtSubscribe int
}

func (b *bluBroker) replay(ctx context.Context) {
	for _, msg := range b.retained {
		_ = b.MockClient.Publish(ctx, bluTopicFilter, msg, 0, true, "replay")
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *bluBroker) Subscribe(ctx context.Context, topic string, qlen uint, subscriber string) (<-chan []byte, error) {
	ch, err := b.MockClient.Subscribe(ctx, topic, qlen, subscriber)
	if err != nil || topic != bluTopicFilter {
		return ch, err
	}
	b.mu.Lock()
	b.subscribed = true
	b.getManyAtSubscribe = b.state.CallCount("kvs.getmany")
	b.mu.Unlock()
	if !b.manualReplay {
		go b.replay(ctx)
	}
	return ch, nil
}

func (b *bluBroker) subscribedAt() (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.subscribed, b.getManyAtSubscribe
}

func bluPayload(mac string, lux, motion int) []byte {
	p, _ := json.Marshal(map[string]interface{}{"address": mac, "illuminance": lux, "motion": motion, "battery": 90})
	return p
}

// TestBluListener_RetainedReplayDoesNotSwitchOn (#985): the retained
// "motion":1 of a followed sensor, replayed by the broker right after the
// subscribe, must not switch the light on. A live motion after the replay
// window must.
func TestBluListener_RetainedReplayDoesNotSwitchOn(t *testing.T) {
	const mac = "aa:bb:cc:dd:ee:50"
	const replayMs = 1200
	buf := withReplayMs(t, readBluListenerScript(t), replayMs)
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))
	b := &bluBroker{MockClient: mqtt.NewMockClient(), state: state, retained: [][]byte{bluPayload(mac, 10, 1)}}
	ctx, cancel := bluContext(t, b, 15*time.Second)
	defer cancel()
	done := runBluListener(ctx, t, buf, state)
	defer func() { cancel(); <-done }()

	if !waitFor(3*time.Second, 10*time.Millisecond, func() bool { ok, _ := b.subscribedAt(); return ok }) {
		t.Fatal("the script never subscribed to " + bluTopicFilter)
	}
	subscribedAt := time.Now()
	if !switchStaysOff(state, 600*time.Millisecond) {
		t.Fatal("a retained motion replayed at subscribe time switched the light on")
	}
	if got := probeScript(t, state, "STATE.replayDropped"); got != "1" {
		t.Fatalf("replayDropped = %s, want 1 (the replayed message must be dropped, not merely missed)", got)
	}

	time.Sleep(time.Until(subscribedAt.Add(replayMs*time.Millisecond + 300*time.Millisecond)))
	_ = b.MockClient.Publish(ctx, bluTopicFilter, bluPayload(mac, 10, 1), 0, false, "live")
	if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
		t.Fatal("a live motion after the replay window did not switch the light on")
	}
}

// TestBluListener_StartupBacklogIsBounded (#985): with 50 retained messages of
// unfollowed sensors on the broker, the script subscribes only after its first
// load, never queues more than a handful of tasks, and still acts on a local
// motion event of the followed sensor within a second of starting.
func TestBluListener_StartupBacklogIsBounded(t *testing.T) {
	const mac = "aa:bb:cc:dd:ee:60"
	buf := withReplayMs(t, readBluListenerScript(t), 600)
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))
	b := &bluBroker{MockClient: mqtt.NewMockClient(), state: state}
	for i := 0; i < 50; i++ {
		b.retained = append(b.retained, bluPayload(fmt.Sprintf("02:00:00:00:%02x:%02x", i/256, i%256), 40, 1))
	}
	ctx, cancel := bluContext(t, b, 15*time.Second)
	defer cancel()

	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- script.RunWithDeviceState(ctx, bluListenerScriptPath, buf, false, state) }()
	defer func() { cancel(); <-done }()

	maxQueue := 0
	var actedAt time.Duration
	injected := false
	for time.Since(start) < 1500*time.Millisecond {
		var n int
		if _, err := fmt.Sscan(probeScript(t, state, "TASK_QUEUE.length"), &n); err == nil && n > maxQueue {
			maxQueue = n
		}
		if !injected && state.CallCount("kvs.getmany") >= 1 {
			injected = true // once: each one queues a Switch.Set task
			injectBluEvent(t, state.EventInjector, mac, 50, 1)
		}
		if actedAt == 0 && switchIsOn(state, "switch:0") {
			actedAt = time.Since(start)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if actedAt == 0 || actedAt > time.Second {
		t.Errorf("local motion of the followed sensor acted on after %v, want within 1s of start", actedAt)
	}
	if got := probeScript(t, state, "STATE.loaded && Object.keys(STATE.follows).length"); got != "1" {
		t.Errorf("first load did not complete with the follow (loaded && follows = %s)", got)
	}
	time.Sleep(900 * time.Millisecond) // let the whole replay burst through
	if maxQueue > 3 {
		t.Errorf("task queue reached %d entries, want at most 3 whatever the number of retained messages", maxQueue)
	}
	ok, atSubscribe := b.subscribedAt()
	if !ok {
		t.Fatal("the script never subscribed")
	}
	if atSubscribe < 1 {
		t.Errorf("subscribed before the first KVS load (KVS.GetMany calls at subscribe: %d)", atSubscribe)
	}
	if got := probeScript(t, state, "STATE.replayDropped"); got == "0" {
		t.Error("no replayed message was dropped: the burst never reached the script, the test proves nothing")
	}
}

// TestBluListener_ConnectAndReconnectReplayDropped (#985, review round 1):
// MQTT is down when the script subscribes. The replay arrives when the broker
// connects, so the window must open from MQTT.setConnectHandler, not at the
// subscribe. The same holds for every later reconnect.
func TestBluListener_ConnectAndReconnectReplayDropped(t *testing.T) {
	const mac = "aa:bb:cc:dd:ee:70"
	const replayMs = 800
	buf := withReplayMs(t, readBluListenerScript(t), replayMs)
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))
	state.ConnectInjector = make(chan []byte, 4)
	state.SetMQTTConnected(false)
	b := &bluBroker{MockClient: mqtt.NewMockClient(), state: state, retained: [][]byte{bluPayload(mac, 10, 1)}, manualReplay: true}
	ctx, cancel := bluContext(t, b, 20*time.Second)
	defer cancel()
	done := runBluListener(ctx, t, buf, state)
	defer func() { cancel(); <-done }()

	if !waitFor(3*time.Second, 10*time.Millisecond, func() bool { ok, _ := b.subscribedAt(); return ok }) {
		t.Fatal("the script never subscribed (it must not wait for the connection)")
	}
	// Longer than the window: a window opened at the subscribe would be over by now.
	time.Sleep(replayMs*time.Millisecond + 200*time.Millisecond)

	connectAndReplay := func(what string) {
		before := probeScript(t, state, "STATE.replayUntil")
		state.SetMQTTConnected(false)
		state.SetMQTTConnected(true)
		if !waitFor(3*time.Second, 10*time.Millisecond, func() bool {
			return probeScript(t, state, "STATE.replayUntil") != before
		}) {
			t.Fatalf("%s: the connect handler did not open the replay window", what)
		}
		go b.replay(ctx)
		if !switchStaysOff(state, 500*time.Millisecond) {
			t.Fatalf("%s: a retained motion replayed after the connect switched the light on", what)
		}
	}
	connectAndReplay("connect")
	if got := probeScript(t, state, "STATE.replayDropped"); got != "1" {
		t.Fatalf("replayDropped = %s, want 1", got)
	}
	time.Sleep(replayMs * time.Millisecond)
	connectAndReplay("reconnect")

	time.Sleep(replayMs*time.Millisecond + 200*time.Millisecond)
	_ = b.MockClient.Publish(ctx, bluTopicFilter, bluPayload(mac, 10, 1), 0, false, "live")
	if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
		t.Fatal("a live motion after the window did not switch the light on")
	}
}

// TestBluListener_FirstLoadFailureIsRetried (review round 1): a failed first
// load leaves the map empty and the listener inert. It must retry on its own,
// not wait for an unrelated KVS write.
func TestBluListener_FirstLoadFailureIsRetried(t *testing.T) {
	const mac = "aa:bb:cc:dd:ee:80"
	buf := []byte(strings.Replace(string(readBluListenerScript(t)), "retryMs: 5000,", "retryMs: 500,", 1))
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))
	state.FailNextCalls("kvs.getmany", 1, -103)
	ctx, cancel := bluContext(t, mqtt.NewMockClient(), 15*time.Second)
	defer cancel()
	done := runBluListener(ctx, t, buf, state)
	defer func() { cancel(); <-done }()

	injectBluEvent(t, state.EventInjector, mac, 50, 1)
	if !switchStaysOff(state, 200*time.Millisecond) {
		t.Fatal("test setup: the follow was active although the first load failed")
	}
	if !waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		return switchIsOn(state, "switch:0")
	}) {
		t.Fatal("the failed first load was never retried: the follow stayed inactive")
	}
}
