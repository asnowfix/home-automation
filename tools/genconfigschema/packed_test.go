package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func packedTestSchema() *Schema {
	return &Schema{
		Script:      "x.js",
		KVSPrefix:   "script/x/",
		KVSKeysVar:  "XKVSKeys",
		PackedKey:   "config",
		PackVersion: 1,
		Fields: []Field{
			{Name: "enableLogging", Description: "Enable logging when true", Key: "logging", Default: true, Type: "boolean"},
			{Name: "topic", Key: "topic", Default: "x/y", Type: "string", CliOnly: true},
			{Name: "speed", Description: "Own key", Key: "speed", Default: "eco", Type: "string", NoPack: true},
			{Name: "count", Description: "How many", Key: "count", Default: 3.0, Type: "number"},
			{Name: "ratio", Key: "ratio", Default: 0.5, Type: "number"},
		},
		MaxKVSKeyLen: defaultMaxKVSKeyLen,
	}
}

func TestPacked_FieldSets(t *testing.T) {
	s := packedTestSchema()
	names := func(fs []Field) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Name)
		}
		return out
	}
	if got, want := names(s.PackedFields()), []string{"enableLogging", "count", "ratio"}; !reflect.DeepEqual(got, want) {
		t.Errorf("PackedFields = %v, want %v", got, want)
	}
	// Load order: packed first, then the noPack runtime fields; cliOnly never.
	if got, want := names(s.LoadOrderFields()), []string{"enableLogging", "count", "ratio", "speed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("LoadOrderFields = %v, want %v", got, want)
	}
	if got, want := s.PackedDefault(), "1,true,3,0.5"; got != want {
		t.Errorf("PackedDefault = %q, want %q", got, want)
	}
}

func TestGenerateJSPackedConfig(t *testing.T) {
	block, err := GenerateJSPackedConfig(packedTestSchema())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"var CONFIG = {",
		"  // Enable logging when true\n  enableLogging: true,",
		`  speed: "eco",`,
		"  ratio: 0.5\n};",
		`var CONFIG_FIELDS = "enableLogging,count,ratio,speed";`,
		`var CONFIG_KEYS = "logging,count,ratio,speed";`,
		"var CONFIG_PACKED = 3;",
		`var CONFIG_PACK_VERSION = "1";`,
		`var CONFIG_PACKED_KEY = "config";`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("missing %q in:\n%s", want, block)
		}
	}
	for _, bad := range []string{"topic", "CONFIG_SCHEMA", "description", "type:"} {
		if strings.Contains(block, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, block)
		}
	}
}

func TestGenerateGo_Packed(t *testing.T) {
	src, err := GenerateGo(packedTestSchema(), GoOptions{Package: "script", SourceJSON: "x.json", KVSKeys: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := formatGo(src); err != nil {
		t.Fatalf("generated Go does not parse: %v\n%s", err, src)
	}
	for _, want := range []string{
		"var XPackedFields = []string{\n\t\"enable_logging\",\n\t\"count\",\n\t\"ratio\",\n}",
		`XPackedKVSKey = "script/x/config"`,
		"XPackVersion = 1",
		"XPackedMaxLen = 253",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
}

func TestValidatePacked(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Schema)
		want   string // substring of the error; "" means valid
	}{
		{"valid", func(*Schema) {}, ""},
		{"string field in the packed set", func(s *Schema) { s.Fields[2].NoPack = false }, "string fields cannot be packed"},
		{"version missing", func(s *Schema) { s.PackVersion = 0 }, "packVersion"},
		{"version without packedKey", func(s *Schema) { s.PackedKey = "" }, "without \"packedKey\""},
		{"noPack without packedKey", func(s *Schema) { s.PackedKey = ""; s.PackVersion = 0 }, "noPack"},
		{"packed key collides with a field key", func(s *Schema) { s.Fields[3].Key = "config" }, "collides"},
		{"packed key too long", func(s *Schema) { s.PackedKey = strings.Repeat("k", 40) }, "KVS key limit"},
		{"null default in the packed set", func(s *Schema) { s.Fields[3].Default = nil }, "non-null default"},
		{"value too long", func(s *Schema) {
			for i := 0; i < 60; i++ {
				s.Fields = append(s.Fields, Field{Name: "f" + strings.Repeat("a", i), Key: "k" + strings.Repeat("a", i%20), Default: 1234567.0, Type: "number"})
			}
		}, "KVS value limit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := packedTestSchema()
			c.mutate(s)
			err := s.Validate()
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
}

// A schema that does not opt in generates exactly what it did before #864:
// the checked-in garden.js block is reproduced byte for byte.
func TestRegenerateJS_NonPackedIsByteIdentical(t *testing.T) {
	schema, err := LoadSchema("../../internal/shelly/scripts/garden.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if schema.Packed() {
		t.Fatal("garden must not be packed")
	}
	buf, err := os.ReadFile("../../internal/shelly/scripts/garden.js")
	if err != nil {
		t.Fatal(err)
	}
	got, err := regenerateJSSource(schema, string(buf))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(buf) {
		t.Fatal("regenerating garden.js changed it: run `make generate` and inspect the diff")
	}
}

// The checked-in pool-pump.js block is what the generator produces today.
func TestRegenerateJS_PoolPumpUpToDate(t *testing.T) {
	schema, err := LoadSchema("../../internal/shelly/scripts/pool-pump.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	buf, err := os.ReadFile("../../internal/shelly/scripts/pool-pump.js")
	if err != nil {
		t.Fatal(err)
	}
	got, err := regenerateJSSource(schema, string(buf))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(buf) {
		t.Fatal("pool-pump.js generated block is stale: run `make generate`")
	}
}

// packedFieldOrder pins, per pack version, the packed fields' order. The
// decoder only checks the version and the element count, so reordering or
// removing a field without bumping the version would silently mis-assign
// every value of a device that already holds a packed value. Appending is
// allowed (the count check sends old values through the per-key fallback);
// the pinned list is then a prefix. To change the order: bump packVersion in
// pool-pump.schema.json and add the new version here.
var packedFieldOrder = map[int][]string{
	1: {
		"enableLogging", "ecoSpeed", "daySpeed", "maxSpeed", "temperatureThreshold",
		"poolVolume", "turnover", "maxFlowRate", "maxRpm", "ecoRpm", "dayRpm", "maxTemp",
		"solarEnabled", "solarStartThresholdW", "solarStopThresholdW", "solarStartDelayMs",
		"solarStopDelayMs", "solarMinTurnover", "solarMaxTurnover", "solarStaleMs", "overrideMs",
	},
}

func TestPoolPumpPackedOrderPinnedToVersion(t *testing.T) {
	schema, err := LoadSchema("../../internal/shelly/scripts/pool-pump.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	pinned, ok := packedFieldOrder[schema.PackVersion]
	if !ok {
		t.Fatalf("packVersion %d has no pinned field order: add it to packedFieldOrder in this test", schema.PackVersion)
	}
	var got []string
	for _, f := range schema.PackedFields() {
		got = append(got, f.Name)
	}
	if len(got) < len(pinned) || !reflect.DeepEqual(got[:len(pinned)], pinned) {
		t.Fatalf("packed field order changed without a packVersion bump (version %d)\n got %v\nwant prefix %v", schema.PackVersion, got, pinned)
	}
}
