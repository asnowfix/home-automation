package blu

import (
	"context"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	scripts "github.com/asnowfix/home-automation/internal/shelly/scripts"
	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
)

const bluPublisherScriptPath = "blu-publisher.js"

// runBluPublisher runs blu-publisher.js against a "ble" component config and
// reports how many times the script started the BLE scanner.
func runBluPublisher(t *testing.T, bleConfig map[string]interface{}) int {
	t.Helper()
	buf, err := fs.ReadFile(scripts.GetFS(), bluPublisherScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", bluPublisherScriptPath, err)
	}
	state := &script.DeviceState{
		KVS:             map[string]interface{}{},
		Storage:         make(map[string]interface{}),
		ComponentConfig: map[string]interface{}{"ble": bleConfig},
	}

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		5*time.Second,
	)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, bluPublisherScriptPath, buf, false, state)
	}()

	// Init is synchronous apart from the KVS.List chain; give it time to settle
	// so "never started" is distinguished from "not started yet".
	waitFor(2*time.Second, 50*time.Millisecond, func() bool { return state.BLEScannerStarts() > 0 })
	time.Sleep(200 * time.Millisecond)
	cancel()
	<-done
	return state.BLEScannerStarts()
}

// TestBluPublisher_StartsScannerWhenBLEConfigHasNoEnableKey is the regression
// test for firmware >= 2.0.0, which removed ble.config.enable (scanning is
// automatic): the script used to read the missing key as "Bluetooth disabled"
// and exit at init without starting the scanner. This is the config measured
// on volets-gym-1/-2 (S2PMG3, fw 2.1.0) on 2026-10-20.
func TestBluPublisher_StartsScannerWhenBLEConfigHasNoEnableKey(t *testing.T) {
	cfg := map[string]interface{}{"rpc": map[string]interface{}{"enable": false}}
	if got := runBluPublisher(t, cfg); got != 1 {
		t.Fatalf("BLE.Scanner.Start called %d times, want 1 (config without \"enable\" must not mean disabled)", got)
	}
}

// TestBluPublisher_StartsScannerWhenBLEEnabled covers firmware < 2.0.0 with
// Bluetooth switched on: behaviour must be unchanged.
func TestBluPublisher_StartsScannerWhenBLEEnabled(t *testing.T) {
	cfg := map[string]interface{}{"enable": true, "rpc": map[string]interface{}{"enable": false}}
	if got := runBluPublisher(t, cfg); got != 1 {
		t.Fatalf("BLE.Scanner.Start called %d times, want 1", got)
	}
}

// TestBluPublisher_PayloadCarriesRelayID (#850): every published payload
// names the publishing device ("relay"), read once at script start from
// Shelly.getDeviceInfo().id, so the daemon can tell which relays heard one
// advertisement. The emulator's device id is a fixed synthetic one.
func TestBluPublisher_PayloadCarriesRelayID(t *testing.T) {
	const mac = "aa:bb:cc:00:11:22"
	const wantRelay = "shellyplus1-b8d61a85a970" // emulator's Shelly.getDeviceInfo().id
	buf, err := fs.ReadFile(scripts.GetFS(), bluPublisherScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", bluPublisherScriptPath, err)
	}
	state := &script.DeviceState{
		KVS:                  map[string]interface{}{},
		Storage:              make(map[string]interface{}),
		ComponentConfig:      map[string]interface{}{"ble": map[string]interface{}{"enable": true}},
		ScheduleEvalInjector: make(chan []byte, 4),
	}
	mc := mqtt.NewMockClient()
	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mc),
		10*time.Second,
	)
	defer cancel()

	published, err := mc.Subscribe(ctx, "shelly-blu/events/"+mac, 4, "test")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, bluPublisherScriptPath, buf, false, state)
	}()
	waitFor(2*time.Second, 50*time.Millisecond, func() bool { return state.BLEScannerStarts() > 0 })

	req, _ := json.Marshal(map[string]string{
		"code": `emitData({address:"` + mac + `",rssi:-70,pid:3,motion:1})`,
	})
	state.ScheduleEvalInjector <- req

	select {
	case msg := <-published:
		var got map[string]interface{}
		if err := json.Unmarshal(msg, &got); err != nil {
			t.Fatalf("payload %q is not JSON: %v", msg, err)
		}
		if got["relay"] != wantRelay {
			t.Errorf("relay = %v, want %q (payload %s)", got["relay"], wantRelay, msg)
		}
		if got["address"] != mac || got["pid"] != float64(3) {
			t.Errorf("existing payload keys changed: %s", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no MQTT message published")
	}
	cancel()
	<-done
}

// TestBluPublisher_PublishesRepeatedPacketIDs (#849): a repeated BTHome packet id is
// still published. The publisher used to drop a packet whose pid equalled the previous
// one, which saves no battery (the sensor already transmitted) and hid repeated motion
// advertisements from blu-listener.js, the only component that decides how long a light stays on.
func TestBluPublisher_PublishesRepeatedPacketIDs(t *testing.T) {
	const mac = "aa:bb:cc:00:11:33"
	buf, err := fs.ReadFile(scripts.GetFS(), bluPublisherScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", bluPublisherScriptPath, err)
	}
	state := &script.DeviceState{
		KVS:                  map[string]interface{}{},
		Storage:              make(map[string]interface{}),
		ComponentConfig:      map[string]interface{}{"ble": map[string]interface{}{"enable": true}},
		ScheduleEvalInjector: make(chan []byte, 4),
	}
	mc := mqtt.NewMockClient()
	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mc),
		10*time.Second,
	)
	defer cancel()
	published, err := mc.Subscribe(ctx, "shelly-blu/events/"+mac, 8, "test")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, bluPublisherScriptPath, buf, false, state)
	}()
	waitFor(2*time.Second, 50*time.Millisecond, func() bool { return state.BLEScannerStarts() > 0 })

	// One BTHome v2 frame: device info 0x40, packet id 0x00 = 5, motion 0x21 = 1. Fed twice, same pid.
	// The emulator lacks two device built-ins the decode path uses: String.prototype.at returns a
	// character (the device's returns the byte value BTHomeDecoder expects) and btoa is undefined
	// (sanitizeBTHomeFrame); polyfill both for this test only. The payload content is not asserted.
	scan := `(function(){try{String.prototype.at=function(i){return this.charCodeAt(i)};btoa=function(s){return "b64"};BLEScanCallback(BLE.Scanner.SCAN_RESULT,{addr:"` + mac +
		`",rssi:-70,service_data:{fcd2:"\x40\x00\x05\x21\x01"}});return "ok"}catch(e){return "ERR:"+e}})()`
	for i := 0; i < 2; i++ {
		req, _ := json.Marshal(map[string]string{"code": scan})
		state.ScheduleEvalInjector <- req
	}

	for i := 0; i < 2; i++ {
		select {
		case msg := <-published:
			var got map[string]interface{}
			if err := json.Unmarshal(msg, &got); err != nil || got["pid"] != float64(5) {
				t.Fatalf("message %d: pid/JSON wrong: %s (%v)", i+1, msg, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of 2 messages published: a repeated packet id must still be published", i)
		}
	}
	cancel()
	<-done
}

// TestBluPublisher_DoesNotStartScannerWhenBLEExplicitlyDisabled covers
// firmware < 2.0.0 with Bluetooth switched off: an explicit enable:false must
// still keep the scanner off.
func TestBluPublisher_DoesNotStartScannerWhenBLEExplicitlyDisabled(t *testing.T) {
	cfg := map[string]interface{}{"enable": false, "rpc": map[string]interface{}{"enable": false}}
	if got := runBluPublisher(t, cfg); got != 0 {
		t.Fatalf("BLE.Scanner.Start called %d times, want 0 (explicit enable:false must disable)", got)
	}
}

// startReloadPublisher runs blu-publisher.js with a status injector (the way a
// device announces a KVS write, #984) and returns what is needed to feed it
// advertisements and watch what it publishes.
func startReloadPublisher(t *testing.T, kvs map[string]interface{}, before func(*script.DeviceState), macs ...string) (state *script.DeviceState, published map[string]<-chan []byte, stop func()) {
	t.Helper()
	buf, err := fs.ReadFile(scripts.GetFS(), bluPublisherScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", bluPublisherScriptPath, err)
	}
	state = &script.DeviceState{
		KVS:                  kvs,
		Storage:              make(map[string]interface{}),
		ComponentConfig:      map[string]interface{}{"ble": map[string]interface{}{"enable": true}},
		ScheduleEvalInjector: make(chan []byte, 16),
		StatusInjector:       make(chan []byte, 16),
	}
	if before != nil {
		before(state)
	}
	buf = []byte(strings.Replace(string(buf), "retryMs: 5000,", "retryMs: 300,", 1))
	mc := mqtt.NewMockClient()
	ctx, cancel := bluContext(t, mc, 15*time.Second)
	published = map[string]<-chan []byte{}
	for _, mac := range macs {
		ch, err := mc.Subscribe(ctx, "shelly-blu/events/"+mac, 8, "test")
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		published[mac] = ch
	}
	done := make(chan error, 1)
	go func() { done <- script.RunWithDeviceState(ctx, bluPublisherScriptPath, buf, false, state) }()
	waitFor(2*time.Second, 20*time.Millisecond, func() bool { return state.BLEScannerStarts() > 0 })
	return state, published, func() { cancel(); <-done }
}

// onFirmware222 makes the emulator answer KVS.GetMany as the Gen3 2.2.2 does.
func onFirmware(fw222 bool) func(*script.DeviceState) {
	return func(d *script.DeviceState) { d.KVSMatchOffsets = fw222 }
}

func emitAdvert(state *script.DeviceState, mac string) {
	req, _ := json.Marshal(map[string]string{"code": `emitData({address:"` + mac + `",rssi:-70,pid:3,motion:1})`})
	state.ScheduleEvalInjector <- req
}

func wasPublished(ch <-chan []byte, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

const bluPubFollowValue = `{"switch_id":"switch:0"}`

// TestBluPublisher_KVSReloadAddsPublishEntry (#984): with no publish entry the
// publisher publishes everything; once publish/shelly-blu/<A> is written (a
// kvs_rev status notification, no "kvs" event), only A is published.
func TestBluPublisher_KVSReloadAddsPublishEntry(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		const a, b = "aa:bb:cc:00:00:0a", "aa:bb:cc:00:00:0b"
		state, pub, stop := startReloadPublisher(t, map[string]interface{}{}, onFirmware(fw222), a, b)
		defer stop()

		emitAdvert(state, b)
		if !wasPublished(pub[b], 2*time.Second) {
			t.Fatal("publish-all mode: B must be published while no publish entry exists")
		}

		before := state.CallCount("kvs.getmany")
		state.WriteKVSExternal("publish/shelly-blu/"+a, bluPubFollowValue)
		waitReloaded(t, state, before)

		emitAdvert(state, b)
		if wasPublished(pub[b], 500*time.Millisecond) {
			t.Error("B was published after the reload: only A is followed now")
		}
		emitAdvert(state, a)
		if !wasPublished(pub[a], 2*time.Second) {
			t.Error("A (followed) was not published")
		}
		if n := state.BLEScannerStarts(); n != 1 {
			t.Errorf("BLE.Scanner.Start called %d times, a reload must not restart the scanner", n)
		}
	})
}

// TestBluPublisher_KVSReloadRemovesPublishEntry (#984): deleting the last
// publish entry puts the publisher back in publish-all mode.
func TestBluPublisher_KVSReloadRemovesPublishEntry(t *testing.T) {
	eachFirmware(t, func(t *testing.T, fw222 bool) {
		const a, b = "aa:bb:cc:00:00:1a", "aa:bb:cc:00:00:1b"
		state, pub, stop := startReloadPublisher(t, map[string]interface{}{"publish/shelly-blu/" + a: bluPubFollowValue}, onFirmware(fw222), a, b)
		defer stop()

		emitAdvert(state, b)
		if wasPublished(pub[b], 500*time.Millisecond) {
			t.Fatal("B was published while only A is followed")
		}

		before := state.CallCount("kvs.getmany")
		state.DeleteKVSExternal("publish/shelly-blu/" + a)
		waitReloaded(t, state, before)

		emitAdvert(state, b)
		if !wasPublished(pub[b], 2*time.Second) {
			t.Fatal("B was not published after the last publish entry was deleted (publish-all expected)")
		}
	})
}

// TestBluPublisher_FailedReloadKeepsMap (#984): a reload that fails must keep
// the previous map. An empty map means publish-all, so installing one on a
// transient error would flood the broker with every sensor in range.
func TestBluPublisher_FailedReloadKeepsMap(t *testing.T) {
	const a, b = "aa:bb:cc:00:00:2a", "aa:bb:cc:00:00:2b"
	state, pub, stop := startReloadPublisher(t, map[string]interface{}{"publish/shelly-blu/" + a: bluPubFollowValue}, nil, a, b)
	defer stop()

	// Make the next reload see an unusable response by breaking Shelly.call.
	req, _ := json.Marshal(map[string]string{"code": `(function(){var c=Shelly.call;Shelly.call=function(m,p,cb,u){ if(m==="KVS.GetMany"){FAILED=(typeof FAILED==="number"?FAILED:0)+1;cb(null,-103,"boom");return;} return c(m,p,cb,u);}})()`})
	state.ScheduleEvalInjector <- req
	time.Sleep(100 * time.Millisecond)

	state.WriteKVSExternal("script/other", "x")
	if !waitFor(3*time.Second, 10*time.Millisecond, func() bool { return probeScript(t, state, "typeof FAILED==='number'?FAILED:0") == "1" }) {
		t.Fatal("the kvs_rev notification did not trigger a reload (the failing stub was never called)")
	}
	if got := probeScript(t, state, "Object.keys(STATE.follows).length"); got != "1" {
		t.Fatalf("follows after a failed reload: %s entries, want the previous 1", got)
	}
	emitAdvert(state, b)
	if wasPublished(pub[b], 500*time.Millisecond) {
		t.Error("B was published after a failed reload: the old map must be kept")
	}
}

// TestBluPublisher_FirstLoadFailureIsRetried (review round 1): if the first
// load fails the publisher publishes everything, which must not last until an
// unrelated KVS write. It retries on its own and then filters.
func TestBluPublisher_FirstLoadFailureIsRetried(t *testing.T) {
	const a, b = "aa:bb:cc:00:00:3a", "aa:bb:cc:00:00:3b"
	state, pub, stop := startReloadPublisher(t, map[string]interface{}{"publish/shelly-blu/" + a: bluPubFollowValue},
		func(d *script.DeviceState) { d.FailNextCalls("kvs.getmany", 1, -103) }, a, b)
	defer stop()

	emitAdvert(state, b)
	if !wasPublished(pub[b], 2*time.Second) {
		t.Fatal("test setup: with the first load failed the publisher should publish everything")
	}
	waitCalls(t, state, "kvs.getmany", 2) // failed call, then the retry
	time.Sleep(100 * time.Millisecond)
	emitAdvert(state, b)
	if wasPublished(pub[b], 500*time.Millisecond) {
		t.Error("B still published after the retry: only A is followed")
	}
	emitAdvert(state, a)
	if !wasPublished(pub[a], 2*time.Second) {
		t.Error("A (followed) was not published")
	}
}
