package scripts

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"
	"github.com/asnowfix/home-automation/pkg/shelly/script"
)

// #931: the boot daily check, and with it the forecast fetch, still runs, but
// only once its delay timer has fired.
func TestPoolPump_BootDailyCheckIsDelayed(t *testing.T) {
	t.Parallel()
	const delay = 5 * time.Second

	fetched := make(chan time.Time, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case fetched <- time.Now():
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	buf := readPoolPumpScriptWithBootDelay(t, int(delay/time.Millisecond))
	deviceState := &script.DeviceState{
		KVS:             pro1KVS(),
		Storage:         map[string]interface{}{"forecast-url": srv.URL + "?daily=sunrise,sunset"},
		Schedules:       pro1Schedules(),
		ComponentStatus: pro1ComponentStatus(),
	}

	ctx, cancel := poolPumpRunContext(t, mqtt.NewMockClient())
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- script.RunWithDeviceState(ctx, "pool-pump.js", buf, false, deviceState)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case at := <-fetched:
		if elapsed := at.Sub(start); elapsed < delay {
			t.Fatalf("forecast fetched %v after start, want at least %v", elapsed, delay)
		}
	case <-time.After(delay + initTimeout):
		t.Fatalf("forecast never fetched within %v", delay+initTimeout)
	}
}
