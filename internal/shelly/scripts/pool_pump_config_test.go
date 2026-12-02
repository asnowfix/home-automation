package scripts

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"
)

// Tests for the packed configuration value (#864 row 4): pool-pump.js reads
// "script/pool-pump/config" (version + the runtime fields) instead of 21
// per-key values, and falls back to the per-key values — writing the packed
// value afterwards — when it is absent or unusable.

const (
	cfgPrefix    = "script/pool-pump/"
	cfgPackedKey = cfgPrefix + "config"
)

// cfgPerKey is a complete per-key configuration with values that differ from
// every default, in the strings the CLI writes. The runtime keys, in the
// script's load order, with the packed value's elements for them.
var cfgPerKey = []struct{ key, val string }{
	{"logging", "false"},
	{"eco-speed", "1"},
	{"day-speed", "2"},
	{"max-speed", "0"},
	{"temp-threshold", "22.5"},
	{"pool-volume", "50"},
	{"turnover", "6"},
	{"max-flow-rate", "30"},
	{"max-rpm", "2800"},
	{"eco-rpm", "1900"},
	{"day-rpm", "2500"},
	{"max-temp", "34.0"},
	{"solar-enabled", "true"},
	{"solar-start-w", "600"},
	{"solar-stop-w", "300"},
	{"solar-start-delay", "400000"},
	{"solar-stop-delay", "700000"},
	{"solar-min-turnover", "4"},
	{"solar-max-turnover", "8"},
	{"solar-stale-ms", "350000"},
	{"override-ms", "3600000"},
	{"speed", "max"},
}

// cfgPacked is the packed value matching cfgPerKey (everything but speed).
const cfgPacked = "1,false,1,2,0,22.5,50,6,30,2800,1900,2500,34.0,true,600,300,400000,700000,4,8,350000,3600000"

// cfgKeyNames is the set of KVS keys that belong to the config load.
func cfgKeyNames() map[string]bool {
	m := map[string]bool{cfgPackedKey: true}
	for _, kv := range cfgPerKey {
		m[cfgPrefix+kv.key] = true
	}
	return m
}

func cfgPerKeyKVS(skip ...string) map[string]interface{} {
	kvs := map[string]interface{}{}
	for _, kv := range cfgPerKey {
		kvs[cfgPrefix+kv.key] = kv.val
	}
	for _, s := range skip {
		delete(kvs, cfgPrefix+s)
	}
	return kvs
}

// cfgProbeResult is what the probe appended to the script reports once the
// config load has finished.
type cfgProbeResult struct {
	Config map[string]interface{} `json:"config"`
	Gets   []string               `json:"gets"`
}

// Prepended: record every KVS.Get key. Appended: once loadConfig has
// finished (STATE.deviceType set, load state released) dump CONFIG and the
// recorded keys into a KVS key the test reads. Both only observe.
const cfgProbeHead = `var PROBE_GETS = [];
var PROBE_RAW = Shelly.call;
Shelly.call = function (m, p, c, u) { if (m === "KVS.Get") PROBE_GETS.push(p.key); return PROBE_RAW(m, p, c, u); };
`

const cfgProbeTail = `
var PROBE_DONE = false;
Timer.set(100, true, function () {
  if (PROBE_DONE || !STATE.deviceType || CL !== null) return;
  PROBE_DONE = true;
  Shelly.call("KVS.Set", {key: "probe/state", value: JSON.stringify({config: CONFIG, gets: PROBE_GETS})});
});
`

// runConfigLoad runs the script on a Pro3 with the given KVS and returns what
// the load did: the probe's report and the final KVS.
func runConfigLoad(t *testing.T, kvs map[string]interface{}) (cfgProbeResult, *script.DeviceState) {
	t.Helper()
	src := cfgProbeHead + string(readPoolPumpScript(t)) + cfgProbeTail

	mc := mqtt.NewMockClient()
	ctx, cancel := poolPumpRunContext(t, mc)
	defer cancel()

	deviceState := &script.DeviceState{
		KVS:             kvs,
		Storage:         make(map[string]interface{}),
		ComponentStatus: pro3ComponentStatus(),
		Schedules:       poolPumpSchedules(),
	}
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, "pool-pump.js", []byte(src), false, deviceState)
	}()

	ok := waitFor(initTimeout, 100*time.Millisecond, func() bool {
		_, exists := deviceState.KVSString("probe/state")
		return exists
	})
	cancel()
	<-done
	if !ok {
		t.Fatalf("timed out waiting for the config load to finish")
	}

	raw, _ := deviceState.KVSString("probe/state")
	var res cfgProbeResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("probe report %q: %v", raw, err)
	}
	return res, deviceState
}

// configGets returns the KVS.Get keys of the config load, in order.
func configGets(res cfgProbeResult) []string {
	names := cfgKeyNames()
	var out []string
	for _, k := range res.Gets {
		if names[k] {
			out = append(out, k)
		}
	}
	return out
}

// cfgLoaded are the CONFIG values cfgPerKey yields, by field name.
var cfgLoaded = map[string]interface{}{
	"enableLogging": false, "ecoSpeed": 1.0, "daySpeed": 2.0, "maxSpeed": 0.0,
	"temperatureThreshold": 22.5, "poolVolume": 50.0, "turnover": 6.0, "maxFlowRate": 30.0,
	"maxRpm": 2800.0, "ecoRpm": 1900.0, "dayRpm": 2500.0, "maxTemp": 34.0,
	"solarEnabled": true, "solarStartThresholdW": 600.0, "solarStopThresholdW": 300.0,
	"solarStartDelayMs": 400000.0, "solarStopDelayMs": 700000.0, "solarMinTurnover": 4.0,
	"solarMaxTurnover": 8.0, "solarStaleMs": 350000.0, "overrideMs": 3600000.0,
	"preferredSpeed": "max",
}

func assertConfig(t *testing.T, got map[string]interface{}, want map[string]interface{}) {
	t.Helper()
	for k, w := range want {
		if got[k] != w {
			t.Errorf("CONFIG.%s = %v (%T), want %v", k, got[k], got[k], w)
		}
	}
}

func TestPoolPumpConfig_PackedValueIsReadWithTwoGets(t *testing.T) {
	t.Parallel()
	kvs := map[string]interface{}{
		cfgPackedKey:           cfgPacked,
		cfgPrefix + "speed":    "max",
		cfgPrefix + "eco-rpm":  "1", // a stale per-key value: the packed value wins
		cfgPrefix + "turnover": "99",
	}
	res, ds := runConfigLoad(t, kvs)

	if got, want := configGets(res), []string{cfgPackedKey, cfgPrefix + "speed"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("config KVS.Get calls = %v, want %v", got, want)
	}
	assertConfig(t, res.Config, cfgLoaded)
	if v, _ := ds.KVSString(cfgPackedKey); v != cfgPacked {
		t.Errorf("packed value was rewritten: %q", v)
	}
}

func TestPoolPumpConfig_FallbackWritesPackedValue(t *testing.T) {
	t.Parallel()
	res, ds := runConfigLoad(t, cfgPerKeyKVS())

	if n := len(configGets(res)); n != 1+len(cfgPerKey) {
		t.Errorf("config KVS.Get calls = %d, want %d (packed + every per-key)", n, 1+len(cfgPerKey))
	}
	assertConfig(t, res.Config, cfgLoaded)
	if v, _ := ds.KVSString(cfgPackedKey); v != cfgPacked {
		t.Errorf("packed value written = %q, want %q", v, cfgPacked)
	}
}

func TestPoolPumpConfig_MigrationRoundTripsToTwoGets(t *testing.T) {
	t.Parallel()
	_, ds := runConfigLoad(t, cfgPerKeyKVS())
	// Second boot on the KVS the first boot left behind.
	delete(ds.KVS, "probe/state")
	res, _ := runConfigLoad(t, ds.KVSSnapshot())
	if n := len(configGets(res)); n != 2 {
		t.Errorf("second boot made %d config KVS.Get calls (%v), want 2", n, configGets(res))
	}
	assertConfig(t, res.Config, cfgLoaded)
}

func TestPoolPumpConfig_MissingPerKeyUsesDefaultAndDoesNotWrite(t *testing.T) {
	t.Parallel()
	// A missing packed member blocks the migration write; a missing speed
	// (not a packed member) keeps its default and still allows it.
	for _, missing := range []string{"override-ms", "logging", "speed"} {
		missing := missing
		t.Run(missing, func(t *testing.T) {
			t.Parallel()
			res, ds := runConfigLoad(t, cfgPerKeyKVS(missing))

			want := map[string]interface{}{}
			for k, v := range cfgLoaded {
				want[k] = v
			}
			switch missing {
			case "override-ms":
				want["overrideMs"] = 7200000.0
			case "speed":
				want["preferredSpeed"] = "eco"
			case "logging":
				want["enableLogging"] = true
			}
			assertConfig(t, res.Config, want)
			v, written := ds.KVSString(cfgPackedKey)
			if missing == "speed" {
				if v != cfgPacked {
					t.Errorf("packed value after a missing speed = %q (written=%v), want %q", v, written, cfgPacked)
				}
			} else if written {
				t.Errorf("packed value written despite a missing packed member: %q", v)
			}
		})
	}
}

func TestPoolPumpConfig_UnusablePackedValueFallsBack(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"other version": "2" + cfgPacked[1:],
		"too few":       "1,false,1,2",
		"too many":      cfgPacked + ",5",
		"empty":         "",
		"not a list":    "garbage",
	}
	for name, packed := range cases {
		name, packed := name, packed
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kvs := cfgPerKeyKVS()
			kvs[cfgPackedKey] = packed
			res, ds := runConfigLoad(t, kvs)

			if n := len(configGets(res)); n != 1+len(cfgPerKey) {
				t.Errorf("config KVS.Get calls = %d, want %d (fallback)", n, 1+len(cfgPerKey))
			}
			assertConfig(t, res.Config, cfgLoaded)
			// Every per-key read had a value, so the packed value is rebuilt.
			if v, _ := ds.KVSString(cfgPackedKey); v != cfgPacked {
				t.Errorf("packed value after fallback = %q, want %q", v, cfgPacked)
			}
		})
	}
}

func TestPoolPumpConfig_NonNumericElementKeepsDefault(t *testing.T) {
	t.Parallel()
	// maxRpm (element 9) is garbage: that field keeps its default (2900), the
	// others decode normally.
	parts := strings.Split(cfgPacked, ",")
	parts[9] = "abc"
	kvs := map[string]interface{}{
		cfgPackedKey:        strings.Join(parts, ","),
		cfgPrefix + "speed": "max",
	}
	res, _ := runConfigLoad(t, kvs)

	want := map[string]interface{}{}
	for k, v := range cfgLoaded {
		want[k] = v
	}
	want["maxRpm"] = 2900.0
	assertConfig(t, res.Config, want)
}
