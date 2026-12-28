package scripts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"
	"github.com/dop251/goja"
)

// #465/#934: pool-pump.js no longer fetches the Open-Meteo forecast. It
// publishes a subscription to the daemon's fetch proxy and caches the reduced
// result the daemon publishes, retained, on this device's own topic. These
// tests stand in for that daemon: they publish the result directly, and
// capture the subscription the script publishes.

// poolPumpFakeForecastURL is seeded into Storage["forecast-url"] so the script
// finds a stored URL (it must contain "daily=", the script's own sanity check)
// and skips Shelly.DetectLocation. Nothing ever fetches it: the device does
// not.
const poolPumpFakeForecastURL = "https://forecast.invalid/v1/forecast?latitude=0&longitude=0&daily=sunrise,sunset"

const (
	poolPumpSubscribeTopic = "myhome/fetch/subscribe"
	// The emulator's Shelly.getDeviceInfo() always answers this id
	// (pkg/shelly/script/run.go).
	poolPumpEmulatedDeviceID = "shellyplus1-b8d61a85a970"
	poolPumpForecastTopic    = "myhome/fetch/" + poolPumpEmulatedDeviceID + "/pool-forecast"
)

// poolPumpBroker is a MockClient that behaves like a real broker in the two
// ways these tests need: it keeps the last retained message per topic and
// replays it to a subscriber the moment it subscribes (the MockClient alone
// drops a message published before the script subscribed, which is what made
// #511 republish every 50 ms), and it records every publish and subscription.
type poolPumpBroker struct {
	*mqtt.MockClient

	mu       sync.Mutex
	retained map[string][]byte
	sent     map[string][][]byte
	subbed   map[string]bool
}

func newPoolPumpBroker() *poolPumpBroker {
	return &poolPumpBroker{
		MockClient: mqtt.NewMockClient(),
		retained:   map[string][]byte{},
		sent:       map[string][][]byte{},
		subbed:     map[string]bool{},
	}
}

// Retain stores msg as the topic's retained message, as if published before
// the script ever subscribed (a message left over from a previous boot).
func (b *poolPumpBroker) Retain(topic string, msg []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.retained[topic] = append([]byte(nil), msg...)
}

func (b *poolPumpBroker) Publish(ctx context.Context, topic string, msg []byte, qos byte, retained bool, publisherName string) error {
	b.mu.Lock()
	b.sent[topic] = append(b.sent[topic], append([]byte(nil), msg...))
	if retained {
		b.retained[topic] = append([]byte(nil), msg...)
	}
	b.mu.Unlock()
	return b.MockClient.Publish(ctx, topic, msg, qos, retained, publisherName)
}

func (b *poolPumpBroker) Subscribe(ctx context.Context, topic string, qlen uint, subscriber string) (<-chan []byte, error) {
	ch, err := b.MockClient.Subscribe(ctx, topic, qlen, subscriber)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.subbed[topic] = true
	msg, ok := b.retained[topic]
	b.mu.Unlock()
	if ok {
		// Delivered through the MockClient so it lands on ch like any other
		// message (qlen > 0, so this never blocks).
		_ = b.MockClient.Publish(ctx, topic, msg, 0, false, "replay")
	}
	return ch, nil
}

func (b *poolPumpBroker) Sent(topic string) [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]byte(nil), b.sent[topic]...)
}

func (b *poolPumpBroker) Subscribed(topic string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.subbed[topic]
}

// poolPumpForecastJSON is the object the daemon publishes: the transform's
// four fields plus the daemon-added ts, unix seconds (fetchproxy
// Service.publish()).
func poolPumpForecastJSON(maxTempC float64, peakHour int, sunriseH, sunsetH float64, ts int64) []byte {
	b, err := json.Marshal(map[string]interface{}{
		"max_temp_c": maxTempC,
		"peak_hour":  peakHour,
		"sunrise_h":  sunriseH,
		"sunset_h":   sunsetH,
		"ts":         ts,
	})
	if err != nil {
		panic(err)
	}
	return b
}

// poolPumpForecastHourFromClock converts "HH:MM" to the fractional hour the
// daemon-side transform produces from the equivalent Open-Meteo timestamp.
func poolPumpForecastHourFromClock(t *testing.T, clock string) float64 {
	t.Helper()
	var h, m int
	if _, err := fmt.Sscanf(clock, "%d:%d", &h, &m); err != nil {
		t.Fatalf("bad clock string %q: %v", clock, err)
	}
	return float64(h) + float64(m)/60
}

// poolPumpForecastPayload is a fresh, hot (40C, above poolPumpWindowKVS's
// temp-threshold, so 'summer') forecast peaking at peakHour.
func poolPumpForecastPayload(t *testing.T, peakHour int, sunrise, sunset string) []byte {
	t.Helper()
	return poolPumpForecastJSON(40, peakHour,
		poolPumpForecastHourFromClock(t, sunrise), poolPumpForecastHourFromClock(t, sunset), time.Now().Unix())
}

// poolPumpWinterForecastPayload is a fresh forecast under the threshold, so
// decideModeFromForecast() selects 'winter' (the no-timings arm of #509).
func poolPumpWinterForecastPayload() []byte {
	return poolPumpForecastJSON(10, 12, 6, 20, time.Now().Unix())
}

// runPoolPumpOn is runPoolPump with a caller-supplied MQTT client and boot
// check delay.
func runPoolPumpOn(t *testing.T, d *script.DeviceState, mc mqtt.Client, bootDelayMs int) (stop func()) {
	t.Helper()
	buf := readPoolPumpScriptWithBootDelay(t, bootDelayMs)
	ctx, cancel := poolPumpRunContext(t, mc)
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, "pool-pump.js", buf, false, d)
	}()
	if !waitFor(initTimeout, 100*time.Millisecond, func() bool {
		_, ok := d.KVSValue("script/pool-pump/schedule-mode")
		return ok
	}) {
		cancel()
		<-done
		t.Fatalf("init timeout")
	}
	return func() {
		cancel()
		<-done
	}
}

// probeSeq makes every probe's KVS key unique (see poolPumpProbeSeq).
var proxyProbeSeq atomic.Int64

// probePoolPump evaluates a JS expression inside the running script and returns
// String() of it, via a KVS round trip (the only way to read a JS global).
func probePoolPump(t *testing.T, d *script.DeviceState, expr string) string {
	t.Helper()
	key := fmt.Sprintf("test/probe-%d", proxyProbeSeq.Add(1))
	code := fmt.Sprintf("(function(){try{Shelly.call('KVS.Set',{key:%q,value:String(%s)})}catch(e){}})()", key, expr)
	if err := evalPoolPumpSchedule(d, code); err != nil {
		t.Fatalf("probe %q: %v", expr, err)
	}
	if !waitFor(eventTimeout, 50*time.Millisecond, func() bool {
		_, ok := d.KVSValue(key)
		return ok
	}) {
		t.Fatalf("timed out probing %q", expr)
	}
	v, _ := d.KVSValue(key)
	return fmt.Sprint(v)
}

// === the subscription the pump publishes ===

// poolPumpTransformLine matches the single line of pool-pump.js that holds the
// transform: `var transform = '<js>';`. One literal on one line so that this
// extraction cannot silently pass on a partial match.
var poolPumpTransformLine = regexp.MustCompile(`(?m)^\s*var transform = '([^'\n]*)';$`)

// poolPumpSourceTransform returns the transform text from pool-pump.js itself.
func poolPumpSourceTransform(t *testing.T) string {
	t.Helper()
	buf, err := os.ReadFile(poolPumpScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	m := poolPumpTransformLine.FindAllStringSubmatch(string(buf), -1)
	if len(m) != 1 {
		t.Fatalf("expected exactly one `var transform = '...';` line in pool-pump.js, found %d", len(m))
	}
	return m[0][1]
}

// waitForSubscription returns the one subscription the script published.
func waitForSubscription(t *testing.T, mc *poolPumpBroker) map[string]interface{} {
	t.Helper()
	if !waitFor(initTimeout, 50*time.Millisecond, func() bool { return len(mc.Sent(poolPumpSubscribeTopic)) > 0 }) {
		t.Fatalf("the script never published a subscription to %s", poolPumpSubscribeTopic)
	}
	var sub map[string]interface{}
	if err := json.Unmarshal(mc.Sent(poolPumpSubscribeTopic)[0], &sub); err != nil {
		t.Fatalf("subscription is not JSON: %v", err)
	}
	return sub
}

// TestPoolPump_PublishesWellFormedForecastSubscription is #511's blocker 2:
// nothing used to exercise the outbound publish, so a renamed key or a
// transform the daemon cannot compile would be a silent, permanent forecast
// outage. The key set below is the daemon's fetchproxy.Subscription JSON
// contract (myhome/fetchproxy/pool_pump_transform_test.go checks the same set
// against the Go struct).
func TestPoolPump_PublishesWellFormedForecastSubscription(t *testing.T) {
	t.Parallel()
	mc := newPoolPumpBroker()
	d := &script.DeviceState{
		KVS:             pro1KVS(),
		Storage:         map[string]interface{}{"forecast-url": poolPumpFakeForecastURL},
		Schedules:       pro1Schedules(),
		ComponentStatus: pro1ComponentStatus(),
	}
	stop := runPoolPumpOn(t, d, mc, 200)
	defer stop()

	sub := waitForSubscription(t, mc)

	wantKeys := []string{"device_id", "name", "url", "transform", "interval_seconds", "topic"}
	if len(sub) != len(wantKeys) {
		t.Errorf("subscription has %d keys, want exactly %v: %v", len(sub), wantKeys, sub)
	}
	for _, k := range wantKeys {
		if _, ok := sub[k]; !ok {
			t.Errorf("subscription lacks key %q: %v", k, sub)
		}
	}
	if sub["device_id"] != poolPumpEmulatedDeviceID {
		t.Errorf("device_id = %v, want %s", sub["device_id"], poolPumpEmulatedDeviceID)
	}
	if sub["url"] != poolPumpFakeForecastURL {
		t.Errorf("url = %v, want the stored forecast URL", sub["url"])
	}
	if sub["interval_seconds"] != float64(3600) {
		t.Errorf("interval_seconds = %v, want 3600", sub["interval_seconds"])
	}
	// The result topic must be derived from the same (device_id, name) the
	// daemon keys the subscription on, and be the one the script subscribes to.
	wantTopic := fmt.Sprintf("myhome/fetch/%v/%v", sub["device_id"], sub["name"])
	if sub["topic"] != wantTopic || sub["topic"] != poolPumpForecastTopic {
		t.Errorf("topic = %v, want %s (and the test's own constant %s)", sub["topic"], wantTopic, poolPumpForecastTopic)
	}
	if !waitFor(initTimeout, 50*time.Millisecond, func() bool { return mc.Subscribed(poolPumpForecastTopic) }) {
		t.Errorf("the script never subscribed to its result topic %s", poolPumpForecastTopic)
	}

	// The transform must be exactly the line in the source file and must compile
	// to a function in a bare runtime, as the daemon will run it.
	tf, _ := sub["transform"].(string)
	if tf == "" || tf != poolPumpSourceTransform(t) {
		t.Errorf("published transform differs from the one in pool-pump.js:\n%q", tf)
	}
	vm := goja.New()
	v, err := vm.RunString("(" + tf + ")")
	if err != nil {
		t.Fatalf("transform does not compile: %v", err)
	}
	if _, ok := goja.AssertFunction(v); !ok {
		t.Fatalf("transform is not a function")
	}

	// Once per boot: nothing republishes it afterwards (the boot check ran at
	// 200 ms).
	time.Sleep(1500 * time.Millisecond)
	if n := len(mc.Sent(poolPumpSubscribeTopic)); n != 1 {
		t.Errorf("subscription published %d times, want exactly once per boot", n)
	}
}

// TestPoolPump_DetectsLocationWhenNoStoredURL: with no stored forecast URL the
// pump builds one from Shelly.DetectLocation, stores it, and registers that.
func TestPoolPump_DetectsLocationWhenNoStoredURL(t *testing.T) {
	t.Parallel()
	mc := newPoolPumpBroker()
	d := &script.DeviceState{
		KVS:             pro1KVS(),
		Storage:         map[string]interface{}{},
		Schedules:       pro1Schedules(),
		ComponentStatus: pro1ComponentStatus(),
	}
	stop := runPoolPumpOn(t, d, mc, 200)
	defer stop()

	sub := waitForSubscription(t, mc)
	url, _ := sub["url"].(string)
	if !strings.HasPrefix(url, "https://api.open-meteo.com/v1/forecast?latitude=") ||
		!strings.Contains(url, "daily=sunrise,sunset") {
		t.Errorf("subscription url %q is not a location-built Open-Meteo forecast URL", url)
	}
	if !waitFor(eventTimeout, 50*time.Millisecond, func() bool {
		v, ok := d.StorageValue("forecast-url")
		return ok && v == url
	}) {
		t.Errorf("the detected URL was not stored for the next boot")
	}
}

// TestPoolPump_NeverFetchesTheForecastItself: the property the migration
// exists for. Source level (#511 finding 6) and behavioural: a forecast URL
// pointing at a server that fails the test if it is ever hit.
func TestPoolPump_NeverFetchesTheForecastItself(t *testing.T) {
	t.Parallel()
	buf, err := os.ReadFile(poolPumpScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"HTTP.GET", "HTTP.Request"} {
		if strings.Contains(string(buf), banned) {
			t.Errorf("pool-pump.js contains %q: the forecast must be fetched by the daemon", banned)
		}
	}

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	mc := newPoolPumpBroker()
	d := &script.DeviceState{
		KVS:             pro1KVS(),
		Storage:         map[string]interface{}{"forecast-url": srv.URL + "?daily=sunrise,sunset"},
		Schedules:       pro1Schedules(),
		ComponentStatus: pro1ComponentStatus(),
	}
	stop := runPoolPumpOn(t, d, mc, 200)
	defer stop()
	waitForSubscription(t, mc)
	time.Sleep(1500 * time.Millisecond) // the boot daily check has run by now
	if n := hits.Load(); n != 0 {
		t.Errorf("the script fetched the forecast URL itself %d times", n)
	}
}

// === degraded mode ===

// TestPoolPump_ForecastDegradedKeepsLastDecision: no value, a stale value, or a
// value that does not parse leaves the last summer/winter decision alone. The
// pump boots in 'summer'; every payload below is cold (10C), so a pump that
// wrongly used one would flip to 'winter' and rewrite its schedule at the
// daily check.
func TestPoolPump_ForecastDegradedKeepsLastDecision(t *testing.T) {
	now := time.Now()
	cold := func(ts int64) []byte { return poolPumpForecastJSON(10, 12, 6, 20, ts) }
	full := string(cold(now.Unix()))

	cases := []struct {
		name     string
		payload  []byte
		retained bool   // delivered as the broker's retained message at subscribe time
		wantMax  string // STATE.maxForecastTemp afterwards ("null" = ignored)
	}{
		{"absent", nil, false, "null"},
		{"stale_retained_from_previous_boot", cold(now.Add(-5 * time.Hour).Unix()), true, "10"},
		{"stale_live", cold(now.Add(-4 * time.Hour).Unix()), false, "10"},
		{"ts_in_milliseconds", cold(now.UnixMilli()), false, "10"},
		{"ts_missing", []byte(`{"max_temp_c":10,"peak_hour":12,"sunrise_h":6,"sunset_h":20}`), false, "null"},
		{"all_null_with_fresh_ts", []byte(fmt.Sprintf(`{"max_temp_c":null,"peak_hour":null,"sunrise_h":null,"sunset_h":null,"ts":%d}`, now.Unix())), false, "null"},
		{"not_json", []byte("not json"), false, "null"},
		{"truncated_json", []byte(full[:len(full)/2]), false, "null"},
		{"json_but_not_an_object", []byte("42"), false, "null"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mc := newPoolPumpBroker()
			if tc.retained {
				mc.Retain(poolPumpForecastTopic, tc.payload)
			}
			d := &script.DeviceState{
				KVS: poolPumpWindowKVS(poolPumpWideRunHours),
				Storage: map[string]interface{}{
					"schedule-mode": "summer",
					"forecast-url":  poolPumpFakeForecastURL,
				},
				ComponentStatus:      pro1ComponentStatus(),
				Schedules:            poolPumpSummerSchedules(now.Add(2*time.Hour), now.Add(4*time.Hour)),
				ScheduleEvalInjector: make(chan []byte, 8),
			}
			morning := poolPumpScheduleTimespec(d.ScheduleJobs(), "handleMorningStart()")

			stop := runPoolPumpOn(t, d, mc, 300)
			defer stop()
			if !waitFor(initTimeout, 50*time.Millisecond, func() bool { return mc.Subscribed(poolPumpForecastTopic) }) {
				t.Fatal("never subscribed to the result topic")
			}
			if tc.payload != nil && !tc.retained {
				_ = mc.Publish(context.Background(), poolPumpForecastTopic, tc.payload, 0, true, "test")
			}

			// A value that is accepted into the cache (stale ones are: they are
			// only refused at decision time) must show up; one that is refused
			// must NOT show up, and stay that way.
			if tc.wantMax != "null" {
				if !waitFor(eventTimeout, 100*time.Millisecond, func() bool {
					return probePoolPump(t, d, "STATE.maxForecastTemp") == tc.wantMax
				}) {
					t.Fatalf("the payload never reached the cache (want max %s, have %s)",
						tc.wantMax, probePoolPump(t, d, "STATE.maxForecastTemp"))
				}
			} else {
				time.Sleep(1 * time.Second)
				if got := probePoolPump(t, d, "STATE.maxForecastTemp"); got != "null" {
					t.Fatalf("a payload that must be ignored reached the cache: max = %s", got)
				}
				// And a refused payload must not have started the staleness clock.
				if got := probePoolPump(t, d, "STATE.forecastPublishedTs"); got != "0" {
					t.Fatalf("a payload that must be ignored refreshed the staleness clock: %s", got)
				}
			}

			// The daily check (as the sunrise job would fire it) must keep the mode.
			if err := evalPoolPumpSchedule(d, "handleDailyCheck()"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1500 * time.Millisecond)
			if v, _ := d.KVSValue("script/pool-pump/schedule-mode"); v != "summer" {
				t.Errorf("schedule-mode = %v, want summer kept", v)
			}
			if got := poolPumpScheduleTimespec(d.ScheduleJobs(), "handleMorningStart()"); got != morning {
				t.Errorf("morning job rewritten from %q to %q", morning, got)
			}
		})
	}
}

// TestPoolPump_ForecastArrivalDoesNotDecide pins the semantics #511's
// cold-start catch-up used to blur: a forecast arriving only fills the cache;
// the decision is made by the daily check (boot check at +90 s, then sunrise).
// A hot forecast landing on a pump that has already decided 'winter' must not
// flip it by itself.
func TestPoolPump_ForecastArrivalDoesNotDecide(t *testing.T) {
	t.Parallel()
	now := time.Now()
	mc := newPoolPumpBroker()
	d := &script.DeviceState{
		KVS: poolPumpWindowKVS(poolPumpWideRunHours),
		Storage: map[string]interface{}{
			"schedule-mode": "winter",
			"forecast-url":  poolPumpFakeForecastURL,
		},
		ComponentStatus:      pro1ComponentStatus(),
		Schedules:            poolPumpSummerSchedules(now.Add(2*time.Hour), now.Add(4*time.Hour)),
		ScheduleEvalInjector: make(chan []byte, 8),
	}
	stop := runPoolPumpOn(t, d, mc, 300)
	defer stop()
	if !waitFor(initTimeout, 50*time.Millisecond, func() bool { return mc.Subscribed(poolPumpForecastTopic) }) {
		t.Fatal("never subscribed to the result topic")
	}
	time.Sleep(1 * time.Second) // boot check done, with nothing to decide on
	_ = mc.Publish(context.Background(), poolPumpForecastTopic, poolPumpForecastPayload(t, poolPumpWidePeakHour, "00:00", "23:59"), 0, true, "test")
	if !waitFor(eventTimeout, 100*time.Millisecond, func() bool {
		return probePoolPump(t, d, "STATE.maxForecastTemp") == "40"
	}) {
		t.Fatal("the hot forecast never reached the cache")
	}
	time.Sleep(1500 * time.Millisecond)
	if v, _ := d.KVSValue("script/pool-pump/schedule-mode"); v != "winter" {
		t.Fatalf("schedule-mode = %v: a forecast arrival decided the mode by itself", v)
	}
	// ... and the daily check does decide on it.
	if err := evalPoolPumpSchedule(d, "handleDailyCheck()"); err != nil {
		t.Fatal(err)
	}
	if !waitFor(eventTimeout, 100*time.Millisecond, func() bool {
		v, _ := d.KVSValue("script/pool-pump/schedule-mode")
		return v == "summer"
	}) {
		t.Fatalf("the daily check did not decide 'summer' from the cached hot forecast")
	}
}
