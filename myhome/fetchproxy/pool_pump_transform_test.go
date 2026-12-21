package fetchproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// poolPumpScriptPath is internal/shelly/scripts/pool-pump.js, relative to this
// package. The pump (#465, #934) publishes a subscription whose transform is a
// JS string literal in its own source. These tests extract that very text and
// run it through the real Evaluate() and Service the daemon uses, rather than
// trusting a hand copy that could drift from the shipped script.
const poolPumpScriptPath = "../../internal/shelly/scripts/pool-pump.js"

// poolPumpTransformLine matches the one line of pool-pump.js that holds the
// transform: `var transform = '<js>';`. A missing or duplicated line fails the
// test rather than silently testing nothing.
var poolPumpTransformLine = regexp.MustCompile(`(?m)^\s*var transform = '([^'\n]*)';$`)

func readPoolPumpSource(t *testing.T) string {
	t.Helper()
	buf, err := os.ReadFile(poolPumpScriptPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", poolPumpScriptPath, err)
	}
	return string(buf)
}

func readForecastTransform(t *testing.T) string {
	t.Helper()
	m := poolPumpTransformLine.FindAllStringSubmatch(readPoolPumpSource(t), -1)
	if len(m) != 1 {
		t.Fatalf("pool-pump.js: expected exactly one `var transform = '...';` line, found %d", len(m))
	}
	return m[0][1]
}

// openMeteoBody builds a response shaped like Open-Meteo's
// forecast_days=1&hourly=temperature_2m&daily=sunrise,sunset answer
// (synthetic, not captured): metadata, 24 hourly timestamps and temperatures,
// one sunrise/sunset pair.
func openMeteoBody(temps []float64, sunrise, sunset string) []byte {
	times := make([]string, len(temps))
	for i := range times {
		times[i] = fmt.Sprintf("2026-08-07T%02d:00", i)
	}
	body, err := json.Marshal(map[string]interface{}{
		"latitude": 43.52, "longitude": 6.31, "generationtime_ms": 0.0467,
		"utc_offset_seconds": 7200, "timezone": "Europe/Paris", "timezone_abbreviation": "GMT+2",
		"elevation":    38.0,
		"hourly_units": map[string]string{"time": "iso8601", "temperature_2m": "°C"},
		"hourly":       map[string]interface{}{"time": times, "temperature_2m": temps},
		"daily_units":  map[string]string{"time": "iso8601", "sunrise": "iso8601", "sunset": "iso8601"},
		"daily":        map[string]interface{}{"time": []string{"2026-08-07"}, "sunrise": []string{sunrise}, "sunset": []string{sunset}},
	})
	if err != nil {
		panic(err)
	}
	return body
}

func summerTemps() []float64 {
	return []float64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 32, 24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14}
}

// TestPoolPumpForecastTransform_HappyPath runs the shipped transform through the
// real Evaluate() with the real limits and checks every field the pump reads.
func TestPoolPumpForecastTransform_HappyPath(t *testing.T) {
	body := openMeteoBody(summerTemps(), "2026-08-07T06:15", "2026-08-07T20:45")
	out, err := Evaluate(readForecastTransform(t), body, DefaultLimits())
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	var got struct {
		MaxTempC *float64 `json:"max_temp_c"`
		PeakHour *int     `json:"peak_hour"`
		SunriseH *float64 `json:"sunrise_h"`
		SunsetH  *float64 `json:"sunset_h"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", out, err)
	}
	if got.MaxTempC == nil || *got.MaxTempC != 32 {
		t.Errorf("max_temp_c = %v, want 32", got.MaxTempC)
	}
	if got.PeakHour == nil || *got.PeakHour != 12 {
		t.Errorf("peak_hour = %v, want 12 (index of 32)", got.PeakHour)
	}
	if got.SunriseH == nil || *got.SunriseH != 6.25 {
		t.Errorf("sunrise_h = %v, want 6.25 (06:15)", got.SunriseH)
	}
	if got.SunsetH == nil || *got.SunsetH != 20.75 {
		t.Errorf("sunset_h = %v, want 20.75 (20:45)", got.SunsetH)
	}
	// The point of the migration: what reaches the device is the size of the
	// answer, not of the response.
	if len(out) >= len(body)/3 || len(out) > 120 {
		t.Errorf("output %d bytes from a %d-byte body: not the small answer the device is meant to receive", len(out), len(body))
	}
}

// TestPoolPumpForecastTransform_UnusableBodiesYieldNoPublish: a body the pump
// could not use makes the transform throw, so the daemon publishes nothing and
// the last good retained value (and its ts, which then ages out) is left
// alone, instead of a fresh-ts object of nulls that would reset the pump's
// staleness clock (#511 round-1 finding 5).
func TestPoolPumpForecastTransform_UnusableBodiesYieldNoPublish(t *testing.T) {
	good := openMeteoBody(summerTemps(), "2026-08-07T06:15", "2026-08-07T20:45")
	cases := map[string][]byte{
		"not json":               []byte("not json"),
		"empty":                  nil,
		"truncated mid-document": good[:len(good)/2],
		"truncated mid-hourly":   good[:strings.Index(string(good), `"temperature_2m":[`)+30],
		"empty object":           []byte(`{}`),
		"json null":              []byte(`null`),
		"json number":            []byte(`42`),
		"empty hourly":           openMeteoBody([]float64{}, "2026-08-07T06:15", "2026-08-07T20:45"),
		"error object":           []byte(`{"error":true,"reason":"rate limited"}`),
	}
	tf := readForecastTransform(t)
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if out, err := Evaluate(tf, body, DefaultLimits()); err == nil {
				t.Fatalf("expected an error, got %s", out)
			}
		})
	}
}

// TestPoolPumpForecastTransform_TruncatedBodyLeavesRetainedValueUntouched is the
// same through the Service: a good cycle publishes, a truncated upstream body
// publishes nothing more.
func TestPoolPumpForecastTransform_TruncatedBodyLeavesRetainedValueUntouched(t *testing.T) {
	good := openMeteoBody(summerTemps(), "2026-08-07T06:15", "2026-08-07T20:45")
	doer := &countingDoer{body: good}
	svc, mc := newTestServiceForDeps(t, doer)
	svc.limits = DefaultLimits()
	sub := Subscription{
		DeviceID: "pump-1", Name: "pool-forecast", URL: "https://api.open-meteo.com/v1/forecast?daily=x",
		Transform: readForecastTransform(t), Topic: "myhome/fetch/pump-1/pool-forecast",
	}

	svc.runOnce(context.Background(), sub)
	if n := len(mc.Published(sub.Topic)); n != 1 {
		t.Fatalf("good cycle published %d messages, want 1", n)
	}
	doer.mu.Lock()
	doer.body = good[:len(good)/2]
	doer.mu.Unlock()
	svc.runOnce(context.Background(), sub)
	if n := len(mc.Published(sub.Topic)); n != 1 {
		t.Fatalf("a truncated upstream body produced a publish (%d total)", n)
	}
}

// TestPoolPumpForecastTransform_PublishedPayloadCarriesTsInUnixSeconds welds the
// two halves of the protocol (#511 round-1 finding 4): the pump multiplies the
// payload's ts by 1000 and compares it with Date.now(), so the daemon must emit
// a top-level ts in unix seconds next to the transform's own fields.
func TestPoolPumpForecastTransform_PublishedPayloadCarriesTsInUnixSeconds(t *testing.T) {
	doer := &countingDoer{body: openMeteoBody(summerTemps(), "2026-08-07T06:15", "2026-08-07T20:45")}
	svc, mc := newTestServiceForDeps(t, doer)
	svc.limits = DefaultLimits()
	sub := Subscription{
		DeviceID: "pump-1", Name: "pool-forecast", URL: "https://api.open-meteo.com/v1/forecast?daily=x",
		Transform: readForecastTransform(t), Topic: "myhome/fetch/pump-1/pool-forecast",
	}
	before := time.Now().Unix()
	svc.runOnce(context.Background(), sub)
	after := time.Now().Unix()

	msgs := mc.Published(sub.Topic)
	if len(msgs) != 1 {
		t.Fatalf("published %d messages, want 1", len(msgs))
	}
	var got map[string]interface{}
	if err := json.Unmarshal(msgs[0], &got); err != nil {
		t.Fatalf("unmarshal %s: %v", msgs[0], err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"max_temp_c", "peak_hour", "sunrise_h", "sunset_h", "ts"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("payload keys = %v, want %v", keys, want)
	}
	ts, ok := got["ts"].(float64)
	if !ok || int64(ts) < before || int64(ts) > after {
		t.Errorf("ts = %v, want unix seconds within [%d, %d]", got["ts"], before, after)
	}
}

// poolPumpSubscriptionLiteral matches the object literal handed to
// JSON.stringify() in pool-pump.js's publishForecastSubscription().
var poolPumpSubscriptionLiteral = regexp.MustCompile(`(?s)JSON\.stringify\(\{(.*?)\}\)`)

// TestPoolPumpSubscriptionKeysMatchFetchproxyContract: the keys the pump
// publishes are exactly the Subscription JSON tags, and cover every field
// validateSubscription() requires. A rename on either side would be a silent,
// permanent forecast outage (#511 round-1 finding 2). The runtime half (the
// published values, the topic, the transform compiling) is
// TestPoolPump_PublishesWellFormedForecastSubscription in
// internal/shelly/scripts.
func TestPoolPumpSubscriptionKeysMatchFetchproxyContract(t *testing.T) {
	src := readPoolPumpSource(t)
	i := strings.Index(src, "function publishForecastSubscription()")
	if i < 0 {
		t.Fatal("pool-pump.js: publishForecastSubscription() not found")
	}
	m := poolPumpSubscriptionLiteral.FindStringSubmatch(src[i:])
	if m == nil {
		t.Fatal("pool-pump.js: no JSON.stringify({...}) in publishForecastSubscription()")
	}
	keyRe := regexp.MustCompile(`(?m)^\s*(\w+):`)
	var jsKeys []string
	for _, k := range keyRe.FindAllStringSubmatch(m[1], -1) {
		jsKeys = append(jsKeys, k[1])
	}
	sort.Strings(jsKeys)

	var goKeys []string
	rt := reflect.TypeOf(Subscription{})
	for f := 0; f < rt.NumField(); f++ {
		tag := strings.Split(rt.Field(f).Tag.Get("json"), ",")[0]
		if tag != "" && tag != "headers" { // headers is optional and unused by the pump
			goKeys = append(goKeys, tag)
		}
	}
	sort.Strings(goKeys)
	if !reflect.DeepEqual(jsKeys, goKeys) {
		t.Fatalf("pump publishes keys %v, Subscription (minus optional headers) has %v", jsKeys, goKeys)
	}

	// A subscription with exactly those keys, filled in, passes validation.
	obj := map[string]interface{}{}
	for _, k := range jsKeys {
		obj[k] = "x"
	}
	obj["interval_seconds"] = 3600
	raw, _ := json.Marshal(obj)
	var sub Subscription
	if err := json.Unmarshal(raw, &sub); err != nil {
		t.Fatalf("unmarshal into Subscription: %v", err)
	}
	if err := validateSubscription(sub); err != nil {
		t.Fatalf("a subscription with the pump's keys is rejected: %v", err)
	}
}
