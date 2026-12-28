// Package status holds the status-listener.js emulator tests. Its own package,
// like blu/, so it runs as its own test binary (#552).
package status

import (
	"context"
	"encoding/json"
	"io/fs"
	"testing"
	"time"

	scripts "github.com/asnowfix/home-automation/internal/shelly/scripts"
	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/testr"
)

const statusListenerScriptPath = "status-listener.js"

// statusTopic is the exact subscription filter: MockClient matches topics
// exactly and the emulator passes the filter as the callback topic.
const statusTopic = "+/events/rpc"

func waitFor(deadline, poll time.Duration, pred func() bool) bool {
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if pred() {
			return true
		}
		time.Sleep(poll)
	}
	return false
}

func switchIsOn(state *script.DeviceState) bool {
	v, ok := state.ComponentStatusValue("switch:0")
	if !ok {
		return false
	}
	m, ok := v.(map[string]interface{})
	if !ok {
		return false
	}
	on, _ := m["output"].(bool)
	return on
}

// notifyStatus publishes a NotifyStatus of <dev>'s switch:0 on the shared RPC topic.
func notifyStatus(t *testing.T, ctx context.Context, mc *mqtt.MockClient, dev string, output bool) {
	t.Helper()
	msg, _ := json.Marshal(map[string]interface{}{
		"src":    dev,
		"method": "NotifyStatus",
		"params": map[string]interface{}{"switch:0": map[string]interface{}{"output": output}},
	})
	if err := mc.Publish(ctx, statusTopic, msg, 0, false, "test"); err != nil {
		t.Fatal(err)
	}
}

func startStatusListener(t *testing.T, kvs map[string]interface{}) (state *script.DeviceState, mc *mqtt.MockClient, ctx context.Context, stop func()) {
	t.Helper()
	buf, err := fs.ReadFile(scripts.GetFS(), statusListenerScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", statusListenerScriptPath, err)
	}
	state = &script.DeviceState{
		KVS:     kvs,
		Storage: make(map[string]interface{}),
		ComponentStatus: map[string]interface{}{
			"switch:0": map[string]interface{}{"id": 0, "output": false},
		},
		StatusInjector: make(chan []byte, 16),
	}
	mc = mqtt.NewMockClient()
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(mqtt.NewContextWithClient(logr.NewContext(context.Background(), testr.New(t)), mc), 15*time.Second)
	done := make(chan error, 1)
	go func() { done <- script.RunWithDeviceState(ctx, statusListenerScriptPath, buf, false, state) }()
	time.Sleep(200 * time.Millisecond) // first reload and MQTT.subscribe
	return state, mc, ctx, func() { cancel(); <-done }
}

const followValue = `{"switch_id":"switch:0","follow_id":"switch:0"}`

// TestStatusListener_KVSReloadAddsFollow (#984): a follow/status/<dev> entry
// written while the script runs (announced by a sys kvs_rev status
// notification, no "kvs" event) makes the local switch mirror <dev>.
func TestStatusListener_KVSReloadAddsFollow(t *testing.T) {
	const dev = "shellyplus1-aabbcc000001"
	state, mc, ctx, stop := startStatusListener(t, map[string]interface{}{})
	defer stop()

	notifyStatus(t, ctx, mc, dev, true)
	if waitFor(300*time.Millisecond, 20*time.Millisecond, func() bool { return switchIsOn(state) }) {
		t.Fatal("switch mirrored a device that is not followed yet")
	}

	before := state.CallCount("kvs.getmany")
	state.WriteKVSExternal("follow/status/"+dev, followValue)
	if !waitFor(3*time.Second, 5*time.Millisecond, func() bool { return state.CallCount("kvs.getmany") >= before+1 }) {
		t.Fatalf("no reload after the kvs_rev notification (KVS.GetMany calls: %d, was %d)", state.CallCount("kvs.getmany"), before)
	}

	notifyStatus(t, ctx, mc, dev, true)
	if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state) }) {
		t.Fatal("switch:0 did not mirror the followed device after the reload")
	}
}

// TestStatusListener_KVSReloadRemovesFollow (#984): deleting the follow entry
// stops the mirroring.
func TestStatusListener_KVSReloadRemovesFollow(t *testing.T) {
	const dev = "shellyplus1-aabbcc000002"
	state, mc, ctx, stop := startStatusListener(t, map[string]interface{}{"follow/status/" + dev: followValue})
	defer stop()

	notifyStatus(t, ctx, mc, dev, true)
	if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return switchIsOn(state) }) {
		t.Fatal("test setup: the initial follow did not mirror the device")
	}
	notifyStatus(t, ctx, mc, dev, false)
	if !waitFor(3*time.Second, 20*time.Millisecond, func() bool { return !switchIsOn(state) }) {
		t.Fatal("test setup: full mode did not mirror OFF")
	}

	before := state.CallCount("kvs.getmany")
	state.DeleteKVSExternal("follow/status/" + dev)
	if !waitFor(3*time.Second, 5*time.Millisecond, func() bool { return state.CallCount("kvs.getmany") >= before+1 }) {
		t.Fatal("no reload after the kvs_rev notification")
	}

	notifyStatus(t, ctx, mc, dev, true)
	if waitFor(500*time.Millisecond, 20*time.Millisecond, func() bool { return switchIsOn(state) }) {
		t.Fatal("switch:0 still mirrors a device whose follow entry was deleted")
	}
}
