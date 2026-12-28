package scripts

import (
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/script"
)

// #931: the boot daily check still runs, but only once its delay timer has
// fired. #934: it no longer fetches anything; what it decides on is the
// forecast the daemon retained on the device's result topic. A hot forecast is
// already waiting when the pump subscribes, on a pump seeded 'winter': it must
// stay 'winter' until the boot check's delay has elapsed, then become 'summer'.
func TestPoolPump_BootDailyCheckIsDelayed(t *testing.T) {
	t.Parallel()
	const delay = 5 * time.Second

	now := time.Now()
	mc := newPoolPumpBroker()
	mc.Retain(poolPumpForecastTopic, poolPumpForecastPayload(t, poolPumpWidePeakHour, "00:00", "23:59"))
	deviceState := &script.DeviceState{
		KVS: poolPumpWindowKVS(poolPumpWideRunHours),
		Storage: map[string]interface{}{
			"schedule-mode": "winter",
			"forecast-url":  poolPumpFakeForecastURL,
		},
		Schedules:       poolPumpSummerSchedules(now.Add(2*time.Hour), now.Add(4*time.Hour)),
		ComponentStatus: pro1ComponentStatus(),
	}

	buf := readPoolPumpScriptWithBootDelay(t, int(delay/time.Millisecond))
	ctx, cancel := poolPumpRunContext(t, mc)
	done := make(chan error, 1)
	go func() {
		done <- script.RunWithDeviceState(ctx, "pool-pump.js", buf, false, deviceState)
	}()
	defer func() {
		cancel()
		<-done
	}()

	var initDoneAt time.Time
	if !waitFor(initTimeout, 50*time.Millisecond, func() bool {
		_, ok := deviceState.KVSValue("script/pool-pump/schedule-mode")
		if ok && initDoneAt.IsZero() {
			initDoneAt = time.Now()
		}
		return ok
	}) {
		t.Fatalf("init timeout")
	}

	if !waitFor(initTimeout+delay, 100*time.Millisecond, func() bool {
		v, _ := deviceState.KVSValue("script/pool-pump/schedule-mode")
		return v == "summer"
	}) {
		t.Fatalf("the boot daily check never decided on the retained forecast")
	}
	// The delay timer starts at the end of init, which is no earlier than the
	// moment schedule-mode first appears in KVS, so this bound is conservative.
	if elapsed := time.Since(initDoneAt); elapsed < delay-time.Second {
		t.Fatalf("mode decided %v after init, want at least ~%v", elapsed, delay)
	}
}
