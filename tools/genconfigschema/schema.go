// Package main implements tools/genconfigschema: a generator that reads a
// single JSON schema file per Shelly script (e.g. pool-pump.schema.json) and
// produces both the JS CONFIG_SCHEMA (and, for garden.js, ZONE_KEY_SPECS)
// block(s) injected in place into the .js source, and the Go constants/KVS
// key maps that used to be hand-maintained or regex-scraped from the JS.
//
// See GitHub issue #439 for the design rationale (Option A: JSON is the
// single source of truth; the JS schema block is generated from it, with
// `description` emitted as `//` comments so it never reaches the device).
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// defaultMaxKVSKeyLen is the Shelly KVS key length ceiling. Keys must stay
// strictly below this; see the "// NN chars ✓" comments this generator
// replaces in PoolKVSKeys (internal/myhome/shelly/script/pool.go, pre-#439).
const defaultMaxKVSKeyLen = 42

// maxKVSValueLen is the Shelly KVS value length ceiling used for the packed
// value: the lower of the two figures in the Shelly docs (253 and 255); not
// verified on a device. See docs/pool-pump-config-merge-864.md.
const maxKVSValueLen = 253

// Field describes one CONFIG_SCHEMA entry: a single named, KVS-backed,
// typed configuration value with a default.
type Field struct {
	// Name is the JS/schema property name (camelCase), e.g. "ecoSpeed".
	Name string `json:"name"`
	// Description becomes a `//` comment above the field in the generated
	// JS block — never an object property, so it costs no device heap.
	Description string `json:"description"`
	// Key is the KVS key suffix (kebab-case), appended to the script's
	// KVS prefix, e.g. "eco-speed" -> "script/pool-pump/eco-speed".
	Key string `json:"key"`
	// Default is the JSON-typed default value (bool/number/string/null).
	Default any `json:"default"`
	// Type is the JS runtime type tag used by loadConfig's KVS-value
	// coercion: "boolean" | "number" | "string".
	Type string `json:"type"`
	// CliOnly marks fields written by the CLI but never read at runtime
	// (skipped by the device's KVS-load loop).
	CliOnly bool `json:"cliOnly,omitempty"`
	// Required marks fields that must resolve to a non-null value (KVS or
	// default) or the script refuses to start.
	Required bool `json:"required,omitempty"`
	// NoPack keeps a runtime field out of the packed value (only meaningful
	// when the schema sets packedKey). It stays its own KVS key, e.g. "speed",
	// which the CLI writes at run time and other devices read.
	NoPack bool `json:"noPack,omitempty"`
	// GoConst, when true, emits a `DefaultXxx` Go constant for this field.
	// Not every field has one today (e.g. preferredDeviceId has no default
	// worth naming), so this defaults to false to match current behaviour.
	GoConst bool `json:"goConst,omitempty"`
	// GoConstName overrides the constant name (default: capitalized Name).
	// Used e.g. for "nightRunDurationMs" -> "DefaultNightRunDuration".
	GoConstName string `json:"goConstName,omitempty"`
	// GoConstType overrides the emitted constant's Go type: "" (untyped
	// literal), "float64", or "time.Duration" (value is multiplied by
	// time.Millisecond; only meaningful when Type is "number").
	GoConstType string `json:"goConstType,omitempty"`
}

// ZoneField describes one entry of garden.js's ZONE_KEY_SPECS: a mapping
// from a per-zone struct field to its KVS key suffix. Unlike Field, it has
// no single default (defaults live per zone instance, e.g. ZONE_DEFAULTS).
type ZoneField struct {
	Field       string `json:"field"`
	Key         string `json:"key"`
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

// Schema is the single source of truth for one script's configuration:
// parsed directly by Go (encoding/json) and used to generate both the JS
// CONFIG_SCHEMA block and the Go KVS-key maps/Default constants.
type Schema struct {
	// Script is the target .js file name, e.g. "pool-pump.js".
	Script string `json:"script"`
	// KVSPrefix is prepended to every field's Key, e.g. "script/pool-pump/".
	KVSPrefix string `json:"kvsPrefix"`
	// KVSKeysVar is the generated Go map variable name, e.g. "PoolKVSKeys".
	KVSKeysVar string `json:"kvsKeysVar"`
	// MaxKVSKeyLen overrides the default 42-char Shelly KVS key ceiling.
	MaxKVSKeyLen int `json:"maxKvsKeyLen,omitempty"`
	// PackedKey, when set (e.g. "config"), opts the schema in to the packed
	// layout (#864): one KVS value, "script/<name>/<packedKey>", holding a
	// versioned comma-separated list of every runtime field that is neither
	// cliOnly nor noPack. The JS block then becomes a CONFIG defaults literal
	// plus two name strings instead of CONFIG_SCHEMA. Empty (the default, and
	// garden's case) generates exactly what it did before #864.
	PackedKey string `json:"packedKey,omitempty"`
	// PackVersion is the first element of the packed value. Appending a field
	// is detected by the element count; removing or reordering fields must
	// bump it (pinned by a test).
	PackVersion int `json:"packVersion,omitempty"`
	// Fields are the CONFIG_SCHEMA entries, in declaration order.
	Fields []Field `json:"fields"`
	// ZoneFields, if present, are garden.js's ZONE_KEY_SPECS entries.
	ZoneFields []ZoneField `json:"zoneFields,omitempty"`
	// ZoneFieldKeysVar is the generated Go map variable name for
	// ZoneFields, e.g. "ZoneFieldKeys".
	ZoneFieldKeysVar string `json:"zoneFieldKeysVar,omitempty"`
}

// LoadSchema reads and validates a schema JSON file.
func LoadSchema(path string) (*Schema, error) {
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading schema %s: %w", path, err)
	}
	var s Schema
	if err := json.Unmarshal(buf, &s); err != nil {
		return nil, fmt.Errorf("parsing schema %s: %w", path, err)
	}
	if s.MaxKVSKeyLen == 0 {
		s.MaxKVSKeyLen = defaultMaxKVSKeyLen
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("validating schema %s: %w", path, err)
	}
	return &s, nil
}

// Validate checks structural invariants and the Shelly KVS key length
// budget. It fails generation rather than relying on a human counting
// characters in a comment (see #439).
func (s *Schema) Validate() error {
	if s.Script == "" {
		return fmt.Errorf("schema: \"script\" is required")
	}
	if s.KVSPrefix == "" {
		return fmt.Errorf("schema: \"kvsPrefix\" is required")
	}
	if s.KVSKeysVar == "" {
		return fmt.Errorf("schema: \"kvsKeysVar\" is required")
	}
	seen := map[string]bool{}
	for _, f := range s.Fields {
		if f.Name == "" || f.Key == "" || f.Type == "" {
			return fmt.Errorf("field %+v: name, key and type are all required", f)
		}
		if seen[f.Name] {
			return fmt.Errorf("field %q: duplicate name", f.Name)
		}
		seen[f.Name] = true
		switch f.Type {
		case "boolean", "number", "string":
		default:
			return fmt.Errorf("field %q: unknown type %q (want boolean|number|string)", f.Name, f.Type)
		}
		total := len(s.KVSPrefix) + len(f.Key)
		if total >= s.MaxKVSKeyLen {
			return fmt.Errorf("field %q: KVS key %q%q is %d chars, must be < %d (Shelly KVS key limit)",
				f.Name, s.KVSPrefix, f.Key, total, s.MaxKVSKeyLen)
		}
	}
	if err := s.validatePacked(); err != nil {
		return err
	}
	if len(s.ZoneFields) > 0 && s.ZoneFieldKeysVar == "" {
		return fmt.Errorf("schema: \"zoneFieldKeysVar\" is required when \"zoneFields\" is set")
	}
	seenZone := map[string]bool{}
	for _, zf := range s.ZoneFields {
		if zf.Field == "" || zf.Key == "" || zf.Type == "" {
			return fmt.Errorf("zoneField %+v: field, key and type are all required", zf)
		}
		if seenZone[zf.Field] {
			return fmt.Errorf("zoneField %q: duplicate field", zf.Field)
		}
		seenZone[zf.Field] = true
		// Zone keys are namespaced "zoneN-<suffix>"; validate against the
		// worst realistic case (single-digit zone index, "zoneN-" = 6
		// chars) same as the pre-#439 hand test
		// (garden/setup_test.go TestDefaultZoneKVS_KeyLengthBudget).
		const zoneInfix = "zoneN-"
		total := len(s.KVSPrefix) + len(zoneInfix) + len(zf.Key)
		if total >= s.MaxKVSKeyLen {
			return fmt.Errorf("zoneField %q: KVS key %q%q%q is %d chars, must be < %d",
				zf.Field, s.KVSPrefix, zoneInfix, zf.Key, total, s.MaxKVSKeyLen)
		}
	}
	return nil
}

// Packed reports whether the schema opted in to the packed layout.
func (s *Schema) Packed() bool { return s.PackedKey != "" }

// PackedFields returns the fields that go in the packed value, in schema
// order: runtime fields (not cliOnly) that are not noPack. Nil when the
// schema is not packed.
func (s *Schema) PackedFields() []Field {
	if !s.Packed() {
		return nil
	}
	var out []Field
	for _, f := range s.Fields {
		if !f.CliOnly && !f.NoPack {
			out = append(out, f)
		}
	}
	return out
}

// RuntimeFields returns every field the script reads at run time (not
// cliOnly), in schema order.
func (s *Schema) RuntimeFields() []Field {
	var out []Field
	for _, f := range s.Fields {
		if !f.CliOnly {
			out = append(out, f)
		}
	}
	return out
}

// LoadOrderFields returns the runtime fields in the order the script reads
// them: the packed fields first (schema order, which is the order of the
// packed value), then the noPack fields. The first len(PackedFields()) names
// are therefore exactly the packed value's elements 1..N.
func (s *Schema) LoadOrderFields() []Field {
	out := s.PackedFields()
	for _, f := range s.RuntimeFields() {
		if f.NoPack {
			out = append(out, f)
		}
	}
	return out
}

// PackedDefault renders the packed value built from the schema defaults
// (version first, then each default as the CLI would write it).
func (s *Schema) PackedDefault() string {
	parts := []string{strconv.Itoa(s.PackVersion)}
	for _, f := range s.PackedFields() {
		lit, _ := jsLiteral(f)
		parts = append(parts, lit)
	}
	return strings.Join(parts, ",")
}

func (s *Schema) validatePacked() error {
	if !s.Packed() {
		if s.PackVersion != 0 {
			return fmt.Errorf("schema: \"packVersion\" is set without \"packedKey\"")
		}
		for _, f := range s.Fields {
			if f.NoPack {
				return fmt.Errorf("field %q: \"noPack\" is set but the schema has no \"packedKey\"", f.Name)
			}
		}
		return nil
	}
	if s.PackVersion < 1 {
		return fmt.Errorf("schema: \"packVersion\" must be >= 1 when \"packedKey\" is set")
	}
	if total := len(s.KVSPrefix) + len(s.PackedKey); total >= s.MaxKVSKeyLen {
		return fmt.Errorf("packedKey %q%q is %d chars, must be < %d (Shelly KVS key limit)",
			s.KVSPrefix, s.PackedKey, total, s.MaxKVSKeyLen)
	}
	for _, f := range s.Fields {
		if f.Key == s.PackedKey {
			return fmt.Errorf("packedKey %q collides with the key of field %q", s.PackedKey, f.Name)
		}
	}
	packed := s.PackedFields()
	if len(packed) == 0 {
		return fmt.Errorf("schema: \"packedKey\" is set but no field is packable")
	}
	for _, f := range packed {
		// The separator is ',': a string value could contain it, so the
		// packed set is boolean and number only.
		if f.Type == "string" {
			return fmt.Errorf("field %q: string fields cannot be packed (the separator could appear in the value); set \"noPack\": true or \"cliOnly\": true", f.Name)
		}
		if _, err := jsLiteral(f); err != nil || f.Default == nil {
			return fmt.Errorf("field %q: a packed field needs a non-null default", f.Name)
		}
	}
	// Worst case that can be computed here: the defaults. The CLI side
	// re-checks the real value at write time.
	if n := len(s.PackedDefault()); n > maxKVSValueLen {
		return fmt.Errorf("packed value of defaults is %d chars, must be <= %d (Shelly KVS value limit)", n, maxKVSValueLen)
	}
	return nil
}

// camelBoundary matches the point right before an uppercase letter that
// follows a lowercase letter or digit, e.g. the "rS" in "solarStart".
var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// camelToSnake converts a camelCase JS field name to the snake_case Go map
// key used by the hand-maintained PoolKVSKeys/gardenKVSKeys maps this
// generator replaces, e.g. "solarStartThresholdW" -> "solar_start_threshold_w".
func camelToSnake(s string) string {
	return strings.ToLower(camelBoundary.ReplaceAllString(s, "${1}_${2}"))
}

// capitalize upper-cases the first rune, e.g. "ecoSpeed" -> "EcoSpeed". Used
// as the default Go constant name for a field unless GoConstName overrides it.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// GoConstName returns the effective Go constant name for f (DefaultXxx,
// without the "Default" prefix — callers add it).
func (f Field) GoConstNameOrDefault() string {
	if f.GoConstName != "" {
		return f.GoConstName
	}
	return capitalize(f.Name)
}

// GoName returns the snake_case Go map key for f.
func (f Field) GoName() string {
	return camelToSnake(f.Name)
}

// KVSKey returns the full KVS key (prefix + suffix) for f.
func (f Field) KVSKey(prefix string) string {
	return prefix + f.Key
}
