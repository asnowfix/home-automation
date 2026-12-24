// Package blu holds the blu-listener.js emulator tests. It was split out of
// the scripts package (#552) so it runs as its own test binary — go test
// parallelises across packages by default, so this converts what used to be
// dead-serial time in the scripts package into wall clock that overlaps with
// everything else.
package blu

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	scripts "github.com/asnowfix/home-automation/internal/shelly/scripts"
	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
)

const bluListenerScriptPath = "blu-listener.js"

// readBluListenerScript reads via the embedded FS (scripts.GetFS()) rather
// than a bare relative path: `go test` sets the working directory to this
// package's own directory, not the parent scripts/ directory where the .js
// files live.
func readBluListenerScript(t *testing.T) []byte {
	t.Helper()
	buf, err := fs.ReadFile(scripts.GetFS(), bluListenerScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", bluListenerScriptPath, err)
	}
	return buf
}

// waitFor polls pred until it returns true or deadline elapses. Duplicated
// from the scripts package's own waitFor (pool_pump_test.go) rather than
// shared: it is eight lines with no dependency of its own, and extracting a
// shared testutil package for it is not worth the added indirection.
func waitFor(deadline time.Duration, pollInterval time.Duration, pred func() bool) bool {
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if pred() {
			return true
		}
		time.Sleep(pollInterval)
	}
	return false
}

func bluFollowKVS(mac, switchID string, autoOff float64) map[string]interface{} {
	v, _ := json.Marshal(map[string]interface{}{
		"switch_id": switchID,
		"auto_off":  autoOff,
	})
	return map[string]interface{}{
		"follow/shelly-blu/" + mac: string(v),
	}
}

func bluFollowKVSWithBounds(mac, switchID string, autoOff float64, illumMin, illumMax interface{}) map[string]interface{} {
	cfg := map[string]interface{}{
		"switch_id": switchID,
		"auto_off":  autoOff,
	}
	if illumMin != nil {
		cfg["illuminance_min"] = illumMin
	}
	if illumMax != nil {
		cfg["illuminance_max"] = illumMax
	}
	v, _ := json.Marshal(cfg)
	return map[string]interface{}{
		"follow/shelly-blu/" + mac: string(v),
	}
}

// injectBluEvent sends a shelly-blu event via the EventInjector channel.
// The script's onEventData handler routes these to handleBluEvent.
func injectBluEvent(t *testing.T, injector chan []byte, mac string, illuminance int, motion int) {
	t.Helper()
	payload, _ := json.Marshal(map[string]interface{}{
		"address":     mac,
		"illuminance": illuminance,
		"motion":      motion,
		"battery":     90,
	})
	event, _ := json.Marshal(map[string]interface{}{
		"info": map[string]interface{}{
			"event":   "shelly-blu",
			"address": "shelly-blu/events/" + mac,
			"data":    string(payload),
		},
	})
	injector <- event
}

func switchIsOn(deviceState *script.DeviceState, switchKey string) bool {
	if deviceState.ComponentStatus == nil {
		return false
	}
	v, ok := deviceState.ComponentStatusValue(switchKey)
	if !ok {
		return false
	}
	m, ok := v.(map[string]interface{})
	if !ok {
		return false
	}
	on, ok := m["output"].(bool)
	return ok && on
}

func newBluListenerState(kvs map[string]interface{}) *script.DeviceState {
	return &script.DeviceState{
		KVS:     kvs,
		Storage: make(map[string]interface{}),
		ComponentStatus: map[string]interface{}{
			"switch:0": map[string]interface{}{"id": 0, "output": false},
			"switch:1": map[string]interface{}{"id": 1, "output": false},
		},
		EventInjector: make(chan []byte, 8),
	}
}

func runBluListener(ctx context.Context, t *testing.T, buf []byte, state *script.DeviceState) chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, bluListenerScriptPath, buf, false, state)
	}()
	// Allow script to initialize: KVS.List + KVS.Get chain + onLoadFollowsComplete
	time.Sleep(300 * time.Millisecond)
	return done
}

// TestBluListener_MotionTurnsOnSwitch verifies that a BLU motion event from a
// followed MAC turns on the configured switch.
func TestBluListener_MotionTurnsOnSwitch(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:bb:cc:dd:ee:ff"
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		10*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	injectBluEvent(t, state.EventInjector, mac, 50, 1)

	ok := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return switchIsOn(state, "switch:0")
	})
	cancel()
	<-done

	if !ok {
		t.Fatal("switch:0 was not turned on after BLU motion event")
	}
}

// TestBluListener_NoMotionNoAction verifies that a BLU event with motion=0
// does not turn on the switch.
func TestBluListener_NoMotionNoAction(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:bb:cc:dd:ee:01"
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		5*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	injectBluEvent(t, state.EventInjector, mac, 50, 0) // motion=0

	time.Sleep(400 * time.Millisecond)
	cancel()
	<-done

	if switchIsOn(state, "switch:0") {
		t.Fatal("switch:0 was turned on despite motion=0")
	}
}

// TestBluListener_AutoOffTurnsOffSwitch verifies that the auto-off timer fires
// and turns the switch off after the configured duration.
func TestBluListener_AutoOffTurnsOffSwitch(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "11:22:33:44:55:66"
	// 0.3 s auto-off to keep the test fast
	state := newBluListenerState(bluFollowKVS(mac, "switch:0", 0.3))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		10*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	injectBluEvent(t, state.EventInjector, mac, 50, 1)

	onOk := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return switchIsOn(state, "switch:0")
	})
	if !onOk {
		cancel()
		<-done
		t.Fatal("switch:0 was not turned on")
	}

	offOk := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return !switchIsOn(state, "switch:0")
	})
	cancel()
	<-done

	if !offOk {
		t.Fatal("switch:0 was not turned off by auto-off timer")
	}
}

// TestBluListener_IlluminanceTooHigh verifies that when illuminance >= max,
// the switch is NOT turned on.
func TestBluListener_IlluminanceTooHigh(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:11:bb:22:cc:33"
	state := newBluListenerState(bluFollowKVSWithBounds(mac, "switch:0", 0, nil, 100))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		5*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	// illuminance == max (100) → blocked by strict < check
	injectBluEvent(t, state.EventInjector, mac, 100, 1)

	time.Sleep(400 * time.Millisecond)
	cancel()
	<-done

	if switchIsOn(state, "switch:0") {
		t.Fatal("switch:0 was turned on despite illuminance >= illuminance_max")
	}
}

// TestBluListener_IlluminanceTooLow verifies that when illuminance <= min,
// the switch is NOT turned on.
func TestBluListener_IlluminanceTooLow(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:11:bb:22:cc:44"
	state := newBluListenerState(bluFollowKVSWithBounds(mac, "switch:0", 0, 50, nil))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		5*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	// illuminance == min (50) → blocked by strict > check
	injectBluEvent(t, state.EventInjector, mac, 50, 1)

	time.Sleep(400 * time.Millisecond)
	cancel()
	<-done

	if switchIsOn(state, "switch:0") {
		t.Fatal("switch:0 was turned on despite illuminance <= illuminance_min")
	}
}

// TestBluListener_IlluminanceWithinBoundsTurnsOn verifies that an event within
// configured lux bounds does trigger the switch.
func TestBluListener_IlluminanceWithinBoundsTurnsOn(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:11:bb:22:cc:55"
	// min=20, max=100 → illuminance=60 should pass
	state := newBluListenerState(bluFollowKVSWithBounds(mac, "switch:0", 0, 20, 100))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		10*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	injectBluEvent(t, state.EventInjector, mac, 60, 1)

	ok := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return switchIsOn(state, "switch:0")
	})
	cancel()
	<-done

	if !ok {
		t.Fatal("switch:0 was not turned on for illuminance within bounds")
	}
}

// TestBluListener_MotionExtendsAutoOffDespiteIlluminance is the #849 regression:
// the light itself raises the sensor's lux above illuminance_max, so follow-up
// motion events fail the bounds check. They must still push the auto-off delay
// back, so the switch goes off only auto_off seconds after the LAST motion.
func TestBluListener_MotionExtendsAutoOffDespiteIlluminance(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:11:bb:22:cc:66"
	// max=20 lux, auto_off=1.5 s
	state := newBluListenerState(bluFollowKVSWithBounds(mac, "switch:0", 1.5, nil, 20))

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		15*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)
	fail := func(msg string) {
		cancel()
		<-done
		t.Fatal(msg)
	}

	injectBluEvent(t, state.EventInjector, mac, 0, 1) // dark: turns on, timer = 1.5 s
	if !waitFor(5*time.Second, 50*time.Millisecond, func() bool { return switchIsOn(state, "switch:0") }) {
		fail("switch:0 was not turned on")
	}

	time.Sleep(900 * time.Millisecond)
	injectBluEvent(t, state.EventInjector, mac, 50, 1) // lit by the light itself: above max, must still extend

	// t ~= 1.9 s: past the original expiry (1.5 s), before the extended one (~2.4 s)
	time.Sleep(1000 * time.Millisecond)
	if !switchIsOn(state, "switch:0") {
		fail("auto-off was not extended by motion above illuminance_max")
	}

	if !waitFor(5*time.Second, 50*time.Millisecond, func() bool { return !switchIsOn(state, "switch:0") }) {
		fail("switch:0 was not turned off after the extended delay")
	}
	cancel()
	<-done
}

// TestBluListener_KVSReloadPicksUpNewFollow verifies that after a KVS change
// event, a newly configured follow MAC becomes active.
func TestBluListener_KVSReloadPicksUpNewFollow(t *testing.T) {
	buf := readBluListenerScript(t)
	// Start with no follows
	state := newBluListenerState(map[string]interface{}{})

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		10*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)

	// Add follow config to KVS while script is running
	mac := "ff:ee:dd:cc:bb:aa"
	v, _ := json.Marshal(map[string]interface{}{
		"switch_id": "switch:0",
		"auto_off":  0,
	})
	// Written through the accessor: the script goroutine is already running and
	// reading KVS, so a direct map write here races it (#451).
	state.SetKVSValue("follow/shelly-blu/"+mac, string(v))

	// Inject KVS change event to trigger reload
	kvsEvent, _ := json.Marshal(map[string]interface{}{
		"info": map[string]interface{}{
			"event":  "kvs",
			"key":    "follow/shelly-blu/" + mac,
			"action": "set",
		},
	})
	state.EventInjector <- kvsEvent

	// Re-inject a motion event on each poll iteration. Once the async KVS reload
	// chain has installed the new follow (kvs event → task-queue timer → KVS.List
	// → KVS.Get), the next injection will turn the switch on. This avoids a fixed
	// sleep that is fragile under CI load.
	ok := waitFor(8*time.Second, 100*time.Millisecond, func() bool {
		injectBluEvent(t, state.EventInjector, mac, 50, 1)
		return switchIsOn(state, "switch:0")
	})
	cancel()
	<-done

	if !ok {
		t.Fatal("switch:0 not turned on after KVS reload added new follow")
	}
}

// TestBluListener_NonNumericBoundIsLogged is the #986 case: a percentage bound
// is reported and treated as no bound, and the entry stays usable. It reads the
// script's print() output from os.Stdout, so it must not call t.Parallel().
//
// It runs on the goja emulator: it says nothing about stack depth, heap use or
// the minified script on a real device.
func TestBluListener_NonNumericBoundIsLogged(t *testing.T) {
	buf := readBluListenerScript(t)
	mac := "aa:11:bb:22:cc:77"
	kvs := bluFollowKVSWithBounds(mac, "switch:0", 0, nil, "10%")
	// Parsed values that are not objects must be ignored without throwing.
	kvs["follow/shelly-blu/aa:11:bb:22:cc:78"] = "5"
	kvs["follow/shelly-blu/aa:11:bb:22:cc:79"] = `"text"`
	kvs["follow/shelly-blu/aa:11:bb:22:cc:7a"] = "null"
	state := newBluListenerState(kvs)

	out, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()
	output := func() string {
		b, _ := os.ReadFile(out.Name())
		return string(b)
	}

	ctx, cancel := context.WithTimeout(
		mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mqtt.NewMockClient()),
		10*time.Second,
	)
	defer cancel()

	done := runBluListener(ctx, t, buf, state)
	loaded := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return strings.Contains(output(), "Script initialization complete")
	})

	injectBluEvent(t, state.EventInjector, mac, 100000, 1) // far above any limit
	on := waitFor(5*time.Second, 50*time.Millisecond, func() bool {
		return switchIsOn(state, "switch:0")
	})
	cancel()
	<-done
	os.Stdout = stdout
	got := output()

	if !loaded {
		t.Fatalf("follows were not loaded:\n%s", got)
	}
	if !on {
		t.Errorf("switch:0 was not turned on: a percentage bound must mean no bound\n%s", got)
	}
	want := "Ignoring non-numeric illuminance_max for follow/shelly-blu/" + mac + " : 10%"
	if !strings.Contains(got, want) {
		t.Errorf("output lacks %q:\n%s", want, got)
	}
	// The absent illuminance_min and the non-object entries report no bound.
	if n := strings.Count(got, "Ignoring non-numeric"); n != 1 {
		t.Errorf("got %d non-numeric reports, want 1:\n%s", n, got)
	}
	if strings.Contains(got, "JSON parse error") {
		t.Errorf("an entry threw while being processed:\n%s", got)
	}
}
