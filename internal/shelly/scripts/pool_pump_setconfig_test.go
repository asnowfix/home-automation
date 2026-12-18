package scripts

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"
)

// Start-up writes component config only when it differs (#864 row 5).

// setConfigProbe records every *.SetConfig call and, at init step 4
// (Schedule.List, after all config steps), reports them in KVS. The init steps
// run from the task queue, so appending it to the script is early enough.
const setConfigProbe = `
var PROBE_SETS = [];
var PROBE_SW = null;
var PROBE_DONE = false;
var PROBE_RAW = Shelly.call;
Shelly.call = function (m, p, c, u) {
  if (m === "Switch.SetConfig") PROBE_SW = p.config;
  if (m.indexOf(".SetConfig") >= 0) PROBE_SETS.push(m === "Sys.SetConfig" ? m : m + ":" + p.id);
  if (m === "Schedule.List" && !PROBE_DONE) {
    PROBE_DONE = true;
    PROBE_RAW("KVS.Set", {key: "probe/sets", value: JSON.stringify({sets: PROBE_SETS, sw: PROBE_SW, freed: COMPONENT_NAMES === null})});
  }
  return PROBE_RAW(m, p, c, u);
};
`

// wantedPro1Config is the component config a provisioned Pro1 already holds.
func wantedPro1Config() map[string]interface{} {
	return map[string]interface{}{
		"sys":      map[string]interface{}{"device": map[string]interface{}{"sys_btn_toggle": false}},
		"input:0":  map[string]interface{}{"id": 0, "name": "water-supply", "invert": true},
		"input:1":  map[string]interface{}{"id": 1, "name": "high-water", "invert": false},
		"switch:0": map[string]interface{}{"id": 0, "name": "pump-max", "in_mode": "detached"},
	}
}

func TestPoolPump_StartupWritesOnlyDifferingConfig(t *testing.T) {
	t.Parallel()
	set := func(key, field string, value interface{}) func(map[string]interface{}) {
		return func(c map[string]interface{}) { c[key].(map[string]interface{})[field] = value }
	}
	tests := []struct {
		name   string
		change func(map[string]interface{})
		want   []string
	}{
		{"all match", func(map[string]interface{}) {}, []string{}},
		{"sys_btn_toggle on", set("sys", "device", map[string]interface{}{"sys_btn_toggle": true}), []string{"Sys.SetConfig"}},
		{"sys_btn_toggle absent", set("sys", "device", map[string]interface{}{}), []string{"Sys.SetConfig"}},
		{"switch not detached", set("switch:0", "in_mode", "follow"), []string{"Switch.SetConfig:0"}},
		{"switch name", set("switch:0", "name", nil), []string{"Switch.SetConfig:0"}},
		{"input invert", set("input:0", "invert", false), []string{"Input.SetConfig:0"}},
		{"input name", set("input:1", "name", "other"), []string{"Input.SetConfig:1"}},
		{"config unreadable", func(c map[string]interface{}) {
			for k := range c {
				c[k] = nil
			}
		}, []string{"Input.SetConfig:0", "Input.SetConfig:1", "Switch.SetConfig:0", "Sys.SetConfig"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			config := wantedPro1Config()
			tt.change(config)

			ctx, cancel := poolPumpRunContext(t, mqtt.NewMockClient())
			defer cancel()
			ds := &script.DeviceState{
				KVS:             pro1KVS(),
				Storage:         make(map[string]interface{}),
				ComponentStatus: pro1ComponentStatus(),
				ComponentConfig: config,
				Schedules:       pro1Schedules(),
			}
			buf := []byte(string(readPoolPumpScript(t)) + setConfigProbe)
			done := make(chan error, 1)
			go func() {
				done <- script.RunWithDeviceState(ctx, "pool-pump.js", buf, false, ds)
			}()
			ok := waitFor(initTimeout, 100*time.Millisecond, func() bool {
				_, exists := ds.KVSString("probe/sets")
				return exists
			})
			cancel()
			<-done
			if !ok {
				t.Fatalf("timed out waiting for init step 4")
			}

			raw, _ := ds.KVSString("probe/sets")
			var got struct {
				Sets  []string               `json:"sets"`
				Sw    map[string]interface{} `json:"sw"`
				Freed bool                   `json:"freed"`
			}
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatalf("probe report %q: %v", raw, err)
			}
			sort.Strings(got.Sets)
			if !reflect.DeepEqual(got.Sets, tt.want) {
				t.Errorf("SetConfig calls = %v, want %v", got.Sets, tt.want)
			}
			// #938: the firmware rejects in_mode "detached" together with initial_state
			// "match_input" (-103), so both must be sent in the same call.
			if tt.name == "switch not detached" {
				if got.Sw["in_mode"] != "detached" || got.Sw["initial_state"] != "off" {
					t.Errorf("Switch.SetConfig config = %v, want in_mode detached and initial_state off", got.Sw)
				}
			}
			if !got.Freed {
				t.Errorf("COMPONENT_NAMES not released after component setup")
			}
		})
	}
}
