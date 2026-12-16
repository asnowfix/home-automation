package script

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func samplePoolSetupOptions() SetupOptions {
	return SetupOptions{
		PreferredSpeed:       "eco",
		EcoSpeed:             2,
		DaySpeed:             1,
		MaxSpeed:             0,
		NightRunDurationMs:   3600000,
		TemperatureThreshold: 20,
		PoolVolume:           46,
		Turnover:             5,
		MaxFlowRate:          31,
		MaxRpm:               2900,
		EcoRpm:               2000,
		DayRpm:               2600,
		MaxTemp:              35,
		SolarEnabled:         false,
		SolarStartThresholdW: 500,
		SolarStopThresholdW:  200,
		SolarStartDelayMs:    300000,
		SolarStopDelayMs:     600000,
		SolarMinTurnover:     5,
		SolarMaxTurnover:     7,
		SolarStaleMs:         300000,
		OverrideMs:           7200000,
	}
}

func TestPackPoolConfig_BuildsFromPerKeyStrings(t *testing.T) {
	cfg := poolKVSConfig(samplePoolSetupOptions())
	got, err := packPoolConfig(cfg)
	if err != nil {
		t.Fatalf("packPoolConfig: %v", err)
	}
	// Version, then the runtime fields (not speed, not the CLI-only ones) as
	// the CLI writes them per key ("20.0", not "20").
	want := "1,true,2,1,0,20.0,46,5,31,2900,2000,2600,35.0,false,500,200,300000,600000,5,7,300000,7200000"
	if got != want {
		t.Fatalf("packed value\n got %q\nwant %q", got, want)
	}
	if strings.Count(got, ",") != len(PoolPackedFields) {
		t.Fatalf("want %d elements after the version, got %q", len(PoolPackedFields), got)
	}
	// Each element equals the per-key value written for that field.
	parts := strings.Split(got, ",")
	if parts[0] != strconv.Itoa(PoolPackVersion) {
		t.Fatalf("first element %q, want version %d", parts[0], PoolPackVersion)
	}
	for i, name := range PoolPackedFields {
		if parts[i+1] != cfg[PoolKVSKeys[name]] {
			t.Errorf("element %d (%s) = %q, per-key value is %q", i+1, name, parts[i+1], cfg[PoolKVSKeys[name]])
		}
	}
}

func TestPackPoolConfig_ExcludesSpeedAndCliOnly(t *testing.T) {
	for _, name := range PoolPackedFields {
		switch name {
		case "preferred_speed", "mqtt_topic_prefix", "night_run_duration_ms":
			t.Errorf("%s must not be in the packed set", name)
		}
	}
	if PoolPackedKVSKey != "script/pool-pump/config" {
		t.Errorf("PoolPackedKVSKey = %q", PoolPackedKVSKey)
	}
}

func TestPackPoolConfig_Refusals(t *testing.T) {
	good := poolKVSConfig(samplePoolSetupOptions())
	clone := func() map[string]string {
		m := make(map[string]string, len(good))
		for k, v := range good {
			m[k] = v
		}
		return m
	}

	t.Run("missing field", func(t *testing.T) {
		m := clone()
		delete(m, PoolKVSKeys["max_rpm"])
		if _, err := packPoolConfig(m); err == nil {
			t.Fatal("want an error for a packed field with no value")
		}
	})
	t.Run("separator in value", func(t *testing.T) {
		m := clone()
		m[PoolKVSKeys["max_rpm"]] = "1,2"
		if _, err := packPoolConfig(m); err == nil {
			t.Fatal("want an error for a value containing the separator")
		}
	})
	t.Run("over the length limit", func(t *testing.T) {
		m := clone()
		m[PoolKVSKeys["max_rpm"]] = strings.Repeat("9", PoolPackedMaxLen)
		_, err := packPoolConfig(m)
		if err == nil || !strings.Contains(err.Error(), "limit") {
			t.Fatalf("want a length-limit error, got %v", err)
		}
	})
	t.Run("exactly at the limit is accepted", func(t *testing.T) {
		m := clone()
		base, _ := packPoolConfig(m)
		pad := PoolPackedMaxLen - len(base) + len(m[PoolKVSKeys["max_rpm"]])
		m[PoolKVSKeys["max_rpm"]] = strings.Repeat("9", pad)
		got, err := packPoolConfig(m)
		if err != nil || len(got) != PoolPackedMaxLen {
			t.Fatalf("len=%d err=%v, want a %d-char value accepted", len(got), err, PoolPackedMaxLen)
		}
	})
}

func TestPackPoolConfig_TypicalLengthWellUnderLimit(t *testing.T) {
	got, err := packPoolConfig(poolKVSConfig(samplePoolSetupOptions()))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > PoolPackedMaxLen/2 {
		t.Errorf("packed value is %d chars; more than half the %d limit leaves no room to add fields", len(got), PoolPackedMaxLen)
	}
}

// The Go writer and the script must agree on the layout: the script's
// CONFIG_KEYS starts with the packed fields' key suffixes in PoolPackedFields
// order, CONFIG_PACKED is their count and CONFIG_PACK_VERSION the version.
func TestPackedLayout_MatchesScript(t *testing.T) {
	buf, err := os.ReadFile("../../../shelly/scripts/pool-pump.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(buf)
	re := func(p string) []string {
		m := regexp.MustCompile(p).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("pattern %q not found in pool-pump.js", p)
		}
		return m
	}
	n, _ := strconv.Atoi(re(`var CONFIG_PACKED = (\d+);`)[1])
	if n != len(PoolPackedFields) {
		t.Fatalf("script CONFIG_PACKED = %d, Go PoolPackedFields has %d", n, len(PoolPackedFields))
	}
	if v := re(`var CONFIG_PACK_VERSION = "(\d+)";`)[1]; v != strconv.Itoa(PoolPackVersion) {
		t.Fatalf("script pack version %s, Go %d", v, PoolPackVersion)
	}
	if k := re(`var CONFIG_PACKED_KEY = "([a-z0-9-]+)";`)[1]; "script/pool-pump/"+k != PoolPackedKVSKey {
		t.Fatalf("script packed key %q, Go %q", k, PoolPackedKVSKey)
	}
	keys := strings.Split(re(`var CONFIG_KEYS = "([a-z0-9,-]+)";`)[1], ",")
	for i, name := range PoolPackedFields {
		if "script/pool-pump/"+keys[i] != PoolKVSKeys[name] {
			t.Errorf("script CONFIG_KEYS[%d] = %q, Go packed field %s is %q", i, keys[i], name, PoolKVSKeys[name])
		}
	}
}
