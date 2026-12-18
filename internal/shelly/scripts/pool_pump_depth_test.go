package scripts

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"
)

// Call-stack depth at start-up (#864 row 4, device crash 2026-12-02).
//
// The device has a hard stack limit the goja emulator lacks, and the chain
// from the end of loadConfig to the first log() inside enforceOutputState has
// no headroom left (see finishContinueInit's #474 comment): one extra frame
// there killed the script on a Plus1 ("Too much recursion"). The emulator
// cannot reproduce the crash, but it can count frames, so this pins the depth
// at that point to what origin/main has.

// depthProbe is appended to the script: it wraps log() and, the first time
// it is called from inside enforceOutputState, records the number of stack
// frames (new Error().stack lines) in KVS. The wrapper's own frame is
// included, identically for every build, so only differences matter.
const depthProbe = `
var PROBE_LOG = log;
var PROBE_SEEN = false;
log = function () {
  if (!PROBE_SEEN) {
    var st = new Error().stack;
    if (st.indexOf("enforceOutputState") >= 0) {
      PROBE_SEEN = true;
      Shelly.call("KVS.Set", {key: "probe/depth", value: String(st.split("\n").length)});
    }
  }
  return PROBE_LOG.apply(null, arguments);
};
`

// startupDepth runs src on a Pro3 with kvs and returns the frame count at the
// first log() call inside enforceOutputState().
func startupDepth(t *testing.T, src string, kvs map[string]interface{}) int {
	t.Helper()
	mc := mqtt.NewMockClient()
	ctx, cancel := poolPumpRunContext(t, mc)
	defer cancel()

	ds := &script.DeviceState{
		KVS:             kvs,
		Storage:         make(map[string]interface{}),
		ComponentStatus: pro3ComponentStatus(),
		Schedules:       poolPumpSchedules(),
	}
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, "pool-pump.js", []byte(src+depthProbe), false, ds)
	}()
	ok := waitFor(initTimeout, 100*time.Millisecond, func() bool {
		_, exists := ds.KVSString("probe/depth")
		return exists
	})
	cancel()
	<-done
	if !ok {
		t.Fatalf("timed out waiting for start-up to reach enforceOutputState")
	}
	raw, _ := ds.KVSString("probe/depth")
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		t.Fatalf("depth %q: %v", raw, err)
	}
	return n
}

// mainStartupDepth is the frame count measured on origin/main (4f0d0167),
// whose config load ends in loadNextKey -> callback(true). The current script
// must not be deeper, on the migration boot or the packed boot.
const mainStartupDepth = 25

func TestPoolPumpConfig_StartupDepthNotDeeperThanMain(t *testing.T) {
	t.Parallel()
	src := string(readPoolPumpScript(t))
	t.Run("migration boot", func(t *testing.T) {
		t.Parallel()
		if d := startupDepth(t, src, cfgPerKeyKVS()); d > mainStartupDepth {
			t.Errorf("depth at enforceOutputState = %d frames, origin/main has %d: the config-load chain got deeper", d, mainStartupDepth)
		}
	})
	t.Run("packed boot", func(t *testing.T) {
		t.Parallel()
		kvs := map[string]interface{}{cfgPackedKey: cfgPacked, cfgPrefix + "speed": "max"}
		if d := startupDepth(t, src, kvs); d > mainStartupDepth {
			t.Errorf("depth at enforceOutputState = %d frames, origin/main has %d: the config-load chain got deeper", d, mainStartupDepth)
		}
	})
}
