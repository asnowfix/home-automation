package script

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/asnowfix/home-automation/pkg/shelly/mqtt"

	"github.com/dop251/goja"
	"github.com/go-logr/logr"
)

func Run(ctx context.Context, name string, buf []byte, minify bool) error {
	emptyState := &DeviceState{
		KVS:     make(map[string]interface{}),
		Storage: make(map[string]interface{}),
	}
	return RunWithDeviceState(ctx, name, buf, minify, emptyState)
}

// RunWithDeviceState runs a script with a provided device state for testing
func RunWithDeviceState(ctx context.Context, name string, buf []byte, minify bool, deviceState *DeviceState) error {
	log, err := logr.FromContext(ctx)
	if err != nil {
		panic(err)
	}
	if len(buf) == 0 {
		buf, err = fs.ReadFile(scripts, name)
		if err != nil {
			log.Error(err, "Unknown script", "name", name)
			return err
		}
	}

	handlers := make([]handler, 0)

	mc := mqtt.GetClient(ctx)
	if mc == nil {
		err := fmt.Errorf("MQTT client not initialized")
		log.Error(err, "Failed to get MQTT client", "name", name)
		return err
	}

	vm, err := createShellyRuntime(ctx, mc, &handlers, deviceState)
	if err != nil {
		log.Error(err, "Failed to create Shelly runtime", "name", name)
		return err
	}
	out, err := vm.RunScript(name, string(buf))
	if err != nil {
		log.Error(err, "Script evaluation failed", "name", name)
		return err
	}
	log.Info("Script evaluated", "name", name, "out", out)

	// If no handlers, just wait for context cancellation
	if len(handlers) == 0 {
		log.Info("No handlers registered, exiting")
		return nil
	}

	log.Info("Starting event loop", "handlers", len(handlers))

	// Build select cases: context.Done() + all handler channels
	// This function rebuilds the cases array from current handlers
	buildCases := func() []reflect.SelectCase {
		cases := make([]reflect.SelectCase, len(handlers)+1)
		cases[0] = reflect.SelectCase{
			Dir:  reflect.SelectRecv,
			Chan: reflect.ValueOf(ctx.Done()),
		}
		for i, h := range handlers {
			cases[i+1] = reflect.SelectCase{
				Dir:  reflect.SelectRecv,
				Chan: reflect.ValueOf(h.Wait()),
			}
		}
		return cases
	}

	cases := buildCases()
	needsRebuild := false

	// Event loop: wait on all channels simultaneously
	for {
		// Rebuild cases if needed (deferred from previous iteration)
		if needsRebuild {
			cases = buildCases()
			needsRebuild = false
		}

		chosen, value, ok := reflect.Select(cases)

		if chosen == 0 {
			// Context cancelled
			log.Info("Context cancelled, exiting event loop")
			return ctx.Err()
		}

		// Message received from a handler
		if ok {
			handlerIdx := chosen - 1
			msg := value.Bytes()
			handlerCountBefore := len(handlers)
			if err := handlers[handlerIdx].Handle(ctx, vm, msg); err != nil {
				log.Error(err, "Handler failed", "handler", handlerIdx)
			}
			// Check if new handlers were added during Handle()
			if len(handlers) != handlerCountBefore {
				log.Info("Handlers changed, will rebuild cases", "before", handlerCountBefore, "after", len(handlers))
				needsRebuild = true
			}
		} else {
			// Channel closed, remove it from cases
			log.Info("Handler channel closed", "handler", chosen-1)
			// Remove the closed handler
			handlers = append(handlers[:chosen-1], handlers[chosen:]...)

			// If no handlers left, exit
			if len(handlers) == 0 {
				log.Info("All handlers closed, exiting event loop")
				return nil
			}

			// Mark for rebuild at start of next iteration
			needsRebuild = true
		}
	}
}

type handler interface {
	Wait() <-chan []byte
	Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error
}

// createShellyRuntime creates a goja VM with Shelly API placeholders
func createShellyRuntime(ctx context.Context, mc mqtt.Client, handlers *[]handler, deviceState *DeviceState) (*goja.Runtime, error) {
	log, err := logr.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	// Generate unique device identifier (hostname-program-pid)
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
	programName := os.Args[0]
	if i := strings.LastIndex(programName, string(os.PathSeparator)); i != -1 {
		programName = programName[i+1:]
	}
	deviceId := fmt.Sprintf("%s-%s-%d", programName, hostname, os.Getpid())

	// Track MQTT subscriptions by topic for unsubscribe
	mqttSubscriptions := make(map[string]int)

	// Track timers by handle
	timers := make(map[int]*timerHandler)
	nextTimerHandle := 1

	vm := goja.New()

	// Shelly event handler system
	eh := NewEventsHandler(ctx, vm)

	// Define methods map with access to deviceState. ctx/vm/eh let Switch.Set
	// deliver a test-armed nested event (see DeviceState.pendingNestedEvent
	// and #450) synchronously from inside the call, before invoking the
	// script's own callback.
	methods := createMethodsMap(ctx, eh, deviceState, handlers)

	// Shelly object with all APIs from https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#shelly-apis
	shellyObj := vm.NewObject()

	// Shelly.call(method, params, callback, userdata)
	shellyObj.Set("call", func(call goja.FunctionCall) goja.Value {
		method := strings.ToLower(call.Argument(0).String())
		params := call.Argument(1)
		callback := call.Argument(2)
		userdata := goja.Undefined()
		if len(call.Arguments) > 3 {
			userdata = call.Argument(3)
		}

		log.Info("Shelly.call()", "method", method, "params", params.Export())
		deviceState.recordCall(method)
		if code, failed := deviceState.takeCallFailure(method); failed {
			if callable, ok := goja.AssertFunction(callback); ok {
				callable(goja.Undefined(), goja.Null(), vm.ToValue(code), vm.ToValue("injected failure"), userdata)
			}
			return goja.Undefined()
		}

		if fn, ok := methods[method]; ok {
			result, err := fn(vm, method, params, callback, userdata)
			if err != nil {
				log.Error(err, "Shelly.call() failed", "method", method)
				return vm.ToValue(err)
			}
			return vm.ToValue(result)
		} else {
			log.Error(err, "Shelly.call() unknown method", "method", method)
			// Call the callback with null result if provided
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					// Call: callback(result, error_code, error_message, userdata)
					callable(goja.Undefined(), goja.Null(), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return goja.Undefined()
		}
	})

	// Shelly.addStatusHandler(callback, userdata): callbacks are stored and
	// called with each notification a test sends on DeviceState.StatusInjector.
	// Nothing else produces one: the emulator does not synthesise status changes.
	sh := &statusHandlers{}
	connectHandlers := &statusHandlers{}
	startedAt := time.Now()
	// Shelly.getUptimeMs(): milliseconds since the script runtime started.
	shellyObj.Set("getUptimeMs", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(time.Since(startedAt).Milliseconds())
	})
	shellyObj.Set("addStatusHandler", func(call goja.FunctionCall) goja.Value {
		callback := call.Argument(0)
		userdata := goja.Undefined()
		if len(call.Arguments) > 1 {
			userdata = call.Argument(1)
		}
		if callable, ok := goja.AssertFunction(callback); ok {
			sh.handlers = append(sh.handlers, eventHandler{callback: callable, userdata: userdata})
			log.V(1).Info("Shelly.addStatusHandler registered", "handlers", len(sh.handlers))
		} else {
			log.Error(nil, "Shelly.addStatusHandler callback is not a function")
		}
		return goja.Undefined()
	})

	// [Shelly.addEventHandler(callback, userdata)](https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#shellyaddeventhandler-and-shellyaddstatushandler)
	shellyObj.Set("addEventHandler", func(call goja.FunctionCall) goja.Value {
		callback := call.Argument(0)
		userdata := goja.Undefined()
		if len(call.Arguments) > 1 {
			userdata = call.Argument(1)
		}
		log.Info("Shelly.addEventHandler", "userdata", userdata.Export())

		if goja.IsUndefined(callback) || goja.IsNull(callback) {
			log.Error(nil, "Shelly.addEventHandler called without callback")
			return goja.Undefined()
		}

		if callable, ok := goja.AssertFunction(callback); ok {
			eh.AddHandler(callable, userdata)
			log.V(1).Info("Shelly.addEventHandler registered", "handlers", len(eh.handlers))
		} else {
			log.Error(nil, "Shelly.addEventHandler callback is not a function")
		}
		return goja.Undefined()
	})

	// [Shelly.emitEvent(name, data)](https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#shellyemitevent)
	shellyObj.Set("emitEvent", func(call goja.FunctionCall) goja.Value {
		// event received Shell.addEventHandler() after Shelly.emitEvent() looks like:
		// {
		//   "component":"script:2",
		//   "name":"script",
		//   "id":2,
		//   "now":1763316548.15808582305,
		//   "info":{
		//     "component":"script:2",
		//     "id":2,
		//     "event":"user.check_control_loop",
		//     "data":{"reason":"forecast_ready"},
		//     "ts":1763316548.15999984741
		//   }
		// }
		var event struct {
			Component string  `json:"component"`
			Name      string  `json:"name"`
			Id        int     `json:"id"`
			Now       float64 `json:"now"`
			Info      struct {
				Component string    `json:"component"`
				Id        int       `json:"id"`
				Event     string    `json:"event"`
				Data      any       `json:"data,omitempty"`
				Timestamp time.Time `json:"timestamp"`
			} `json:"info"`
		}
		event.Component = "script:1"
		event.Name = "script"
		event.Id = eh.NextId()
		event.Now = float64(time.Now().UnixNano()) / 1e6
		event.Info.Component = event.Component
		event.Info.Id = event.Id
		event.Info.Event = call.Argument(0).String()
		event.Info.Data = call.Argument(1).Export()
		event.Info.Timestamp = time.Unix(0, int64(event.Now*1e6))

		if deviceState != nil {
			deviceState.RecordEmittedEvent(event.Info.Event, event.Info.Data)
		}

		log.V(1).Info("Shelly.emitEvent", "event", event)

		// Send event to channel (non-blocking)
		select {
		case eh.Broadcaster() <- vm.ToValue(event):
		default:
			log.Error(nil, "Event channel full, dropping event", "event", event)
		}

		return goja.Undefined()
	})

	// Shelly.getComponentStatus(component, id)
	shellyObj.Set("getComponentStatus", func(call goja.FunctionCall) goja.Value {
		component := call.Argument(0).String()
		log.V(1).Info("Shelly.getComponentStatus", "component", component)
		if deviceState.ComponentStatus != nil {
			if v, ok := deviceState.ComponentStatusValue(component); ok {
				return vm.ToValue(v)
			}
		}
		return vm.NewObject() // Return empty object when not found
	})

	// Shelly.getComponentConfig(component, id)
	// https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#shellygetcomponentconfig
	shellyObj.Set("getComponentConfig", func(call goja.FunctionCall) goja.Value {
		component := call.Argument(0).String()
		id := 0
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) {
			id = int(call.Argument(1).ToInteger())
		}

		log.Info("Shelly.getComponentConfig()", "component", component, "id", id)

		if v, ok := deviceState.ComponentConfigValue(component); ok {
			return vm.ToValue(v)
		}

		// Return component-specific configuration
		var config map[string]interface{}

		switch component {
		case "switch":
			config = map[string]interface{}{
				"id":                id,
				"name":              nil,
				"in_mode":           "follow",
				"initial_state":     "match_input",
				"auto_on":           false,
				"auto_on_delay":     60.0,
				"auto_off":          false,
				"auto_off_delay":    60.0,
				"power_limit":       4480,
				"voltage_limit":     280,
				"current_limit":     16.0,
				"input_id":          id,
				"temperature_limit": 90,
			}
		case "input":
			config = map[string]interface{}{
				"id":            id,
				"name":          nil,
				"type":          "switch",
				"invert":        false,
				"factory_reset": false,
			}
		case "temperature":
			config = map[string]interface{}{
				"id":           id,
				"name":         nil,
				"report_thr_C": 1.0,
				"offset_C":     0.0,
			}
		case "sys":
			config = map[string]interface{}{
				"device": map[string]interface{}{
					"name":         deviceId,
					"mac":          "AABBCCDDEEFF",
					"fw_id":        "1.0.0-test",
					"discoverable": true,
					"eco_mode":     false,
				},
				"location": map[string]interface{}{
					"tz":  "Europe/Berlin",
					"lat": 52.5200,
					"lon": 13.4050,
				},
				"debug": map[string]interface{}{
					"mqtt": map[string]interface{}{
						"enable": false,
					},
					"websocket": map[string]interface{}{
						"enable": false,
					},
					"udp": map[string]interface{}{
						"addr": nil,
					},
				},
				"ui_data": map[string]interface{}{},
				"rpc_udp": map[string]interface{}{
					"dst_addr":    nil,
					"listen_port": nil,
				},
				"sntp": map[string]interface{}{
					"server": "time.google.com",
				},
				"cfg_rev": 11,
			}
		case "mqtt":
			config = map[string]interface{}{
				"enable":          true,
				"server":          mc.GetServer(),
				"client_id":       deviceId,
				"user":            nil,
				"topic_prefix":    deviceId,
				"rpc_ntf":         true,
				"status_ntf":      false,
				"use_client_cert": false,
				"enable_rpc":      true,
				"enable_control":  true,
			}
		case "wifi":
			config = map[string]interface{}{
				"ap": map[string]interface{}{
					"ssid":    "ShellyMiniG3-AABBCCDDEEFF",
					"is_open": true,
					"enable":  false,
					"range_extender": map[string]interface{}{
						"enable": false,
					},
				},
				"sta": map[string]interface{}{
					"ssid":       "MyWiFi",
					"is_open":    false,
					"enable":     true,
					"ipv4mode":   "dhcp",
					"ip":         nil,
					"netmask":    nil,
					"gw":         nil,
					"nameserver": nil,
				},
				"sta1": map[string]interface{}{
					"ssid":       nil,
					"is_open":    true,
					"enable":     false,
					"ipv4mode":   "dhcp",
					"ip":         nil,
					"netmask":    nil,
					"gw":         nil,
					"nameserver": nil,
				},
				"roam": map[string]interface{}{
					"rssi_thr": -80,
					"interval": 60,
				},
			}
		default:
			// Return empty object for unknown components
			config = map[string]interface{}{}
		}

		return vm.ToValue(config)
	})

	// Shelly.getCurrentScriptId()
	shellyObj.Set("getCurrentScriptId", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(1)
	})

	// Shelly.getDeviceInfo()
	// <https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#shellygetdeviceinfo>
	// {
	// "name": "radiateur-bureau",
	// "id": "shellyplus1-b8d61a85a970",
	// "mac": "B8D61A85A970",
	// "slot": 0,
	// "model": "SNSW-001X16EU",
	// "gen": 2,
	// "fw_id": "20250924-062720/1.7.1-gd336f31",
	// "ver": "1.7.1",
	// "app": "Plus1",
	// "auth_en": false,
	// "auth_domain": null
	// }
	shellyObj.Set("getDeviceInfo", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(map[string]interface{}{
			"name":        "radiateur-bureau",
			"id":          "shellyplus1-b8d61a85a970",
			"mac":         "B8D61A85A970",
			"slot":        0,
			"model":       "SNSW-001X16EU",
			"gen":         2,
			"fw_id":       "20250924-062720/1.7.1-gd336f31",
			"ver":         "1.7.1",
			"app":         "Plus1",
			"auth_en":     false,
			"auth_domain": nil,
		})
	})

	vm.Set("Shelly", shellyObj)

	// Timer object
	timerObj := vm.NewObject()
	timerObj.Set("set", func(call goja.FunctionCall) goja.Value {
		// Timer.set(period, repeat, callback[, userdata]) -> timer_handle
		if len(call.Arguments) < 3 {
			log.Error(nil, "Timer.set requires at least 3 arguments")
			panic("Timer.set requires at least 3 arguments")
		}

		period := int64(call.Argument(0).ToInteger())
		repeat := call.Argument(1).ToBoolean()
		callback := call.Argument(2)
		var userdata goja.Value
		if len(call.Arguments) > 3 {
			userdata = call.Argument(3)
		} else {
			userdata = goja.Undefined()
		}

		if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
			if callable, ok := goja.AssertFunction(callback); ok {
				handle := nextTimerHandle
				nextTimerHandle++

				timer := &timerHandler{
					handle:    handle,
					period:    time.Duration(period) * time.Millisecond,
					repeat:    repeat,
					callable:  callable,
					userdata:  userdata,
					vm:        vm,
					startTime: time.Now(),
				}

				timers[handle] = timer
				*handlers = append(*handlers, timer)

				log.Info("Timer.set()", "handle", handle, "period", period, "repeat", repeat)
				return vm.ToValue(handle)
			}
		}

		log.Error(nil, "Timer.set callback is not a function")
		panic("Timer.set callback is not a function")
	})
	timerObj.Set("clear", func(call goja.FunctionCall) goja.Value {
		// Timer.clear(timer_handle) -> boolean or undefined
		if len(call.Arguments) < 1 {
			return goja.Undefined()
		}

		handle := int(call.Argument(0).ToInteger())
		log.Info("Timer.clear()", "handle", handle)

		if timer, ok := timers[handle]; ok {
			timer.Stop()
			delete(timers, handle)
			return vm.ToValue(true)
		}

		return vm.ToValue(false)
	})
	timerObj.Set("getInfo", func(call goja.FunctionCall) goja.Value {
		// Timer.getInfo(timer_handle) -> object or undefined
		if len(call.Arguments) < 1 {
			return goja.Undefined()
		}

		handle := int(call.Argument(0).ToInteger())

		if timer, ok := timers[handle]; ok {
			info := vm.NewObject()
			if timer.repeat {
				info.Set("interval", timer.period.Milliseconds())
			} else {
				info.Set("interval", 0)
			}
			// Calculate next invocation time in milliseconds uptime
			uptime := time.Since(timer.startTime).Milliseconds()
			next := timer.nextFire.Sub(timer.startTime).Milliseconds()
			info.Set("next", next)
			log.V(1).Info("Timer.getInfo()", "handle", handle, "interval", timer.period.Milliseconds(), "next", next, "uptime", uptime)
			return info
		}

		return goja.Undefined()
	})
	vm.Set("Timer", timerObj)

	// MQTT object
	mqttObj := vm.NewObject()
	// MQTT.subscribe(topic, callback) - 2 parameters per Shelly API docs
	// https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#mqttsubscribe
	mqttObj.Set("subscribe", func(call goja.FunctionCall) goja.Value {

		topic := call.Argument(0).String()
		callback := call.Argument(1)

		log.Info("MQTT.subscribe()", "topic", topic)

		handler, err := mqttSubscribe(ctx, mc, vm, topic, callback)
		if err != nil {
			log.Error(err, "MQTT.subscribe() failed", "topic", topic)
			return vm.ToValue(err)
		}
		// Track the handler index by topic
		handlerIdx := len(*handlers)
		*handlers = append(*handlers, handler)
		mqttSubscriptions[topic] = handlerIdx
		return vm.ToValue(true)
	})
	mqttObj.Set("unsubscribe", func(call goja.FunctionCall) goja.Value {
		topic := call.Argument(0).String()
		log.Info("MQTT.unsubscribe()", "topic", topic)

		// Find the handler for this topic
		if handlerIdx, ok := mqttSubscriptions[topic]; ok {
			if handlerIdx < len(*handlers) {
				if mh, ok := (*handlers)[handlerIdx].(*mqttHandler); ok {
					mh.Close()
					delete(mqttSubscriptions, topic)
					log.Info("Unsubscribed from topic", "topic", topic)
					return vm.ToValue(true)
				}
			}
		}

		log.V(1).Info("Topic not found in subscriptions", "topic", topic)
		return vm.ToValue(false)
	})
	mqttObj.Set("publish", func(call goja.FunctionCall) goja.Value {
		topic := call.Argument(0).String()
		message := call.Argument(1).String()

		log.Info("MQTT.publish()", "topic", topic, "message", message)

		err := mc.Publish(ctx, topic, []byte(message), mqtt.AtLeastOnce, false /*retain*/, "shelly/script/run")
		if err != nil {
			log.Error(err, "MQTT.publish() failed", "topic", topic)
			return vm.ToValue(false)
		}
		return vm.ToValue(true)
	})
	mqttObj.Set("setStatusHandler", func(call goja.FunctionCall) goja.Value {
		log.V(1).Info("MQTT.setStatusHandler placeholder")
		return goja.Undefined()
	})
	// MQTT.isConnected() — https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#mqttisconnected
	// The mock client is always treated as connected.
	mqttObj.Set("isConnected", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(deviceState.MQTTConnected())
	})
	// MQTT.setConnectHandler(cb): one callback, replaced by a later call (assumed
	// per script). Called on DeviceState.SetMQTTConnected(true).
	mqttObj.Set("setConnectHandler", func(call goja.FunctionCall) goja.Value {
		if callable, ok := goja.AssertFunction(call.Argument(0)); ok {
			connectHandlers.handlers = []eventHandler{{callback: callable, userdata: goja.Undefined()}}
		}
		return goja.Undefined()
	})
	vm.Set("MQTT", mqttObj)

	// BLE.Scanner: just enough for gateway scripts to start a scan and
	// subscribe. Starts are counted (DeviceState.BLEScannerStarts) so a test
	// can tell whether the script got as far as starting the scanner. No scan
	// results are ever delivered.
	// https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#blescanner
	bleScannerObj := vm.NewObject()
	bleScannerObj.Set("SCAN_RESULT", 1)
	bleScannerObj.Set("INFINITE_SCAN", -1)
	bleScannerObj.Set("isRunning", func(call goja.FunctionCall) goja.Value {
		deviceState.mu.RLock()
		defer deviceState.mu.RUnlock()
		return vm.ToValue(deviceState.bleScannerRunning)
	})
	bleScannerObj.Set("Start", func(call goja.FunctionCall) goja.Value {
		deviceState.mu.Lock()
		deviceState.bleScannerStarts++
		deviceState.bleScannerRunning = true
		deviceState.mu.Unlock()
		return call.Argument(0)
	})
	bleScannerObj.Set("Stop", func(call goja.FunctionCall) goja.Value {
		deviceState.mu.Lock()
		deviceState.bleScannerRunning = false
		deviceState.mu.Unlock()
		return goja.Undefined()
	})
	bleScannerObj.Set("Subscribe", func(call goja.FunctionCall) goja.Value {
		return goja.Undefined()
	})
	bleObj := vm.NewObject()
	bleObj.Set("Scanner", bleScannerObj)
	vm.Set("BLE", bleObj)

	// Script object
	scriptObj := vm.NewObject()

	// Script.storage object
	storageObj := vm.NewObject()
	storageObj.Set("getItem", func(call goja.FunctionCall) goja.Value {
		key := call.Argument(0).String()
		log.V(1).Info("Script.storage.getItem", "key", key)
		if val, ok := deviceState.StorageValue(key); ok {
			// If the stored value is nil, treat it as missing/NULL and return null
			// without changing the underlying storage. This preserves "cooling-rate": null
			// and similar entries in device.json instead of turning them into "<nil>".
			if val == nil {
				log.V(1).Info("Script.storage.getItem", "key", key, "value", "null (stored nil)")
				return goja.Null()
			}
			// Storage only supports string values, but be defensive in case
			// older state files contain non-string, non-nil types.
			strVal, ok := val.(string)
			if !ok {
				strVal = fmt.Sprint(val)
				deviceState.SetStorageValue(key, strVal)
			}
			log.V(1).Info("Script.storage.getItem", "key", key, "value", strVal)
			return vm.ToValue(strVal)
		}
		// Missing key: return null, do not create it (matches Web Storage API semantics).
		log.V(1).Info("Script.storage.getItem", "key", key, "value", "null (missing)")
		return goja.Null()
	})
	storageObj.Set("setItem", func(call goja.FunctionCall) goja.Value {
		key := call.Argument(0).String()
		// Script.storage follows the Web Storage API semantics and supports
		// only string values. Coerce the value to string using JS semantics.
		valueStr := call.Argument(1).String()
		deviceState.SetStorageValue(key, valueStr)
		// Keep length property roughly in sync with the underlying map.
		storageObj.Set("length", deviceState.StorageLen())
		log.Info("Script.storage.setItem", "key", key, "value", valueStr)
		log.V(1).Info("Script.storage.setItem", "storage_len", deviceState.StorageLen())
		return goja.Undefined()
	})
	// Initialize length property to reflect existing storage contents.
	storageObj.Set("length", deviceState.StorageLen())
	// Provide key(index) to enumerate stored keys, similar to the Web Storage API.
	storageObj.Set("key", func(call goja.FunctionCall) goja.Value {
		idx := int(call.Argument(0).ToInteger())
		if idx < 0 {
			return goja.Null()
		}
		storage := deviceState.GetStorage()
		i := 0
		for k := range storage {
			if i == idx {
				return vm.ToValue(k)
			}
			i++
		}
		return goja.Null()
	})
	scriptObj.Set("storage", storageObj)
	vm.Set("Script", scriptObj)

	// Global print function
	vm.Set("print", func(call goja.FunctionCall) goja.Value {
		args := make([]interface{}, len(call.Arguments))
		for i, arg := range call.Arguments {
			args[i] = arg.Export()
		}
		// Write directly to stdout like a real print function
		fmt.Println(args...)
		return goja.Undefined()
	})

	// Console object with log method
	consoleObj := vm.NewObject()
	consoleObj.Set("log", func(call goja.FunctionCall) goja.Value {
		args := make([]interface{}, len(call.Arguments))
		for i, arg := range call.Arguments {
			args[i] = arg.Export()
		}
		// Write directly to stdout like a real console.log
		fmt.Println(args...)
		return goja.Undefined()
	})
	vm.Set("console", consoleObj)

	// Global JSON object (usually available, but ensure it's there)
	vm.RunString(`
		if (typeof JSON === 'undefined') {
			var JSON = {
				parse: function(s) { return eval('(' + s + ')'); },
				stringify: function(o) { return String(o); }
			};
		}
	`)

	// Add device's events handler to process emitted events
	*handlers = append(*handlers, eh)

	// If the caller provided an event-injection channel (for tests), wire it up
	// so that raw JSON event bytes sent to the channel are forwarded to the
	// script's registered Shelly.addEventHandler callbacks.
	if deviceState.EventInjector != nil {
		*handlers = append(*handlers, &testEventForwarder{
			ch: deviceState.EventInjector,
			eh: eh,
		})
	}

	// Same for status notifications (Shelly.addStatusHandler).
	if deviceState.StatusInjector != nil {
		*handlers = append(*handlers, &statusForwarder{ch: deviceState.StatusInjector, sh: sh})
	}

	if deviceState.ConnectInjector != nil {
		*handlers = append(*handlers, &connectForwarder{ch: deviceState.ConnectInjector, sh: connectHandlers})
	}

	// If the caller provided a schedule-eval-injection channel (for tests),
	// wire it up so a JSON {"code": "..."} sent to it is run against the
	// script's global scope, exactly as a real device's Schedule.eval ->
	// Script.Eval(id, code) would run a due job's code.
	if deviceState.ScheduleEvalInjector != nil {
		*handlers = append(*handlers, &scheduleEvalForwarder{
			ch: deviceState.ScheduleEvalInjector,
		})
	}

	return vm, nil
}

// testEventForwarder is a handler that reads pre-encoded JSON event bytes from
// a test-controlled channel and routes them into the script's event handlers.
// This allows tests to simulate schedule-fired events without needing a real
// Shelly device.
type testEventForwarder struct {
	ch <-chan []byte
	eh *eventsHandler
}

func (f *testEventForwarder) Wait() <-chan []byte { return f.ch }
func (f *testEventForwarder) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	return f.eh.Handle(ctx, vm, msg)
}

// statusHandlers holds the callbacks of Shelly.addStatusHandler.
type statusHandlers struct {
	handlers []eventHandler
}

// statusForwarder reads pre-encoded JSON status notifications from a
// test-controlled channel and calls every Shelly.addStatusHandler callback.
type statusForwarder struct {
	ch <-chan []byte
	sh *statusHandlers
}

func (f *statusForwarder) Wait() <-chan []byte { return f.ch }
func (f *statusForwarder) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	var status map[string]interface{}
	if err := json.Unmarshal(msg, &status); err != nil {
		return fmt.Errorf("statusForwarder: decode status: %w", err)
	}
	obj := vm.ToValue(status)
	for _, h := range f.sh.handlers {
		if _, err := h.callback(goja.Undefined(), obj, h.userdata); err != nil {
			logr.FromContextOrDiscard(ctx).Error(err, "Status handler failed", "status", status)
		}
	}
	return nil
}

// connectForwarder calls the MQTT.setConnectHandler callback for each message.
type connectForwarder struct {
	ch <-chan []byte
	sh *statusHandlers
}

func (f *connectForwarder) Wait() <-chan []byte { return f.ch }
func (f *connectForwarder) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	for _, h := range f.sh.handlers {
		if _, err := h.callback(goja.Undefined(), goja.Undefined(), h.userdata); err != nil {
			logr.FromContextOrDiscard(ctx).Error(err, "MQTT connect handler failed")
		}
	}
	return nil
}

// scheduleEvalForwarder is a handler that reads {"code": "..."} requests from
// a test-controlled channel and runs the code against the running script's
// global scope, on the same goroutine as every other VM access — mirroring
// Schedule.eval's real Script.Eval(id, code) RPC without needing a real
// device or an emulated wall-clock scheduler.
type scheduleEvalForwarder struct {
	ch <-chan []byte
}

func (f *scheduleEvalForwarder) Wait() <-chan []byte { return f.ch }
func (f *scheduleEvalForwarder) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	var req struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(msg, &req); err != nil {
		return fmt.Errorf("scheduleEvalForwarder: decode request: %w", err)
	}
	if _, err := vm.RunString(req.Code); err != nil {
		return fmt.Errorf("scheduleEvalForwarder: eval %q: %w", req.Code, err)
	}
	return nil
}

type methodFunc func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error)

// scheduleID normalises a job's "id" field to an int. Jobs reach
// DeviceState.Schedules either from a Go test fixture (int), from JSON
// (float64) or from AddSchedule (int), so a bare type assertion is not enough.
func scheduleID(v interface{}) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return -1
}

func createMethodsMap(ctx context.Context, eh *eventsHandler, deviceState *DeviceState, handlers *[]handler) map[string]methodFunc {
	log, _ := logr.FromContext(ctx)
	return map[string]methodFunc{
		"shelly.detectlocation": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			// emulate https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/Shelly#shellydetectlocation
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{
						"lat": 52.5200,
						"lon": 13.4050,
						"tz":  "Europe/Berlin",
					}
					// Call: callback(result, error_code, error_message)
					ret, err := callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
					if err != nil {
						return nil, err
					}
					return ret.Export(), nil
				}
			}
			return nil, nil
		},
		// KVS.List — enumerate keys matching an optional "match" pattern.
		// "prefix" is deliberately NOT honoured: the firmware ignores it
		// (KVS.List {prefix:"script/watchdog"} returned all 29 keys, 1.7.5, #984),
		// so honouring it here hid the cost of listing the whole store.
		// https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/KVS#kvslist
		"kvs.list": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			match := ""
			if !goja.IsUndefined(params) && !goja.IsNull(params) {
				paramsObj := params.ToObject(vm)
				if p := paramsObj.Get("match"); p != nil && !goja.IsUndefined(p) && !goja.IsNull(p) {
					match = p.String()
				}
			}

			kvs := deviceState.GetKVS()
			keys := make([]string, 0)
			for k := range kvs {
				if matchKVS(match, k) {
					keys = append(keys, k)
				}
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{"keys": keys}
					ret, err := callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
					if err != nil {
						return nil, err
					}
					return ret.Export(), nil
				}
			}
			return map[string]interface{}{"keys": keys}, nil
		},
		"kvs.get": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			// emulate https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/KVS#kvsget
			paramsObj := params.ToObject(vm)
			key := paramsObj.Get("key").String()

			val, found := deviceState.KVSValue(key)

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					if found {
						result := map[string]interface{}{
							"key":   key,
							"etag":  "0DhkTpVgJk9zc2soEXlpoLrw==",
							"value": val,
						}
						// Call: callback(result, error_code, error_message)
						ret, err := callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
						if err != nil {
							return nil, err
						}
						return ret.Export(), nil
					} else {
						// Key not found - record it as nil so repeated calls don't mutate the map
						deviceState.SetKVSValue(key, nil)
						// Call callback with error code -114 (key not found)
						callable(goja.Undefined(), goja.Null(), vm.ToValue(-114), vm.ToValue("Key not found"), userdata)
						return nil, nil
					}
				}
			}

			// Synchronous call (no callback) — return the value directly so that
			// scripts using loadValue() can read back KVS entries seeded in DeviceState.
			if found && val != nil {
				return map[string]interface{}{
					"key":   key,
					"etag":  "0DhkTpVgJk9zc2soEXlpoLrw==",
					"value": val,
				}, nil
			}
			return nil, nil
		},
		// KVS.GetMany {match, offset}: items are filtered by "match" and PAGED,
		// and "total" is the size of the WHOLE store, not the number of
		// matches (1.7.5: total 29 for any match, 23 items returned for 26
		// matches, #984). A caller must page from offset+len(items) until a
		// page comes back empty.
		"kvs.getmany": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			// emulate https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/KVS#kvsgetmany
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					match := ""
					offset := 0
					if !goja.IsUndefined(params) && !goja.IsNull(params) {
						paramsObj := params.ToObject(vm)
						if p := paramsObj.Get("match"); p != nil && !goja.IsUndefined(p) && !goja.IsNull(p) {
							match = p.String()
						}
						if p := paramsObj.Get("offset"); p != nil && !goja.IsUndefined(p) && !goja.IsNull(p) {
							offset = int(p.ToInteger())
						}
					}
					pageSize := deviceState.KVSPageSize
					if pageSize <= 0 {
						pageSize = defaultKVSPageSize
					}
					kvs := deviceState.GetKVS()
					// offset indexes the WHOLE store (sorted), then match filters and the
					// page holds up to pageSize matches: measured on 1.7.5 with 26 matching
					// keys, offset 0 and 1 gave 23 items, offset 23 gave 4 (it would be 3 if
					// offset counted matches). So offset+len(items) may re-read entries but
					// never skips one.
					all := make([]string, 0, len(kvs))
					for key := range kvs {
						all = append(all, key)
					}
					sort.Strings(all)
					total := len(all)
					if deviceState.KVSMatchOffsets {
						// 2.2.2: filter first; offset indexes the matches
						matches := all[:0:0]
						for _, key := range all {
							if matchKVS(match, key) {
								matches = append(matches, key)
							}
						}
						all = matches
						total = len(matches)
						if offset > 0 && offset >= total {
							callable(goja.Undefined(), goja.Null(), vm.ToValue(-103),
								vm.ToValue(fmt.Sprintf("Invalid argument 'offset': should be >= 0 and < %d!", total)), userdata)
							return nil, nil
						}
					}
					if offset > len(all) {
						offset = len(all)
					}
					keys := make([]string, 0, pageSize)
					for _, key := range all[offset:] {
						if len(keys) >= pageSize {
							break
						}
						if deviceState.KVSMatchOffsets || matchKVS(match, key) {
							keys = append(keys, key)
						}
					}
					items := make([]interface{}, 0, len(keys))
					for _, key := range keys {
						items = append(items, map[string]interface{}{
							"key":   key,
							"etag":  "0DhkTpVgJk9zc2soEXlpoLrw==",
							"value": kvs[key],
						})
					}

					result := map[string]interface{}{
						"items":  items,
						"offset": offset,
						"total":  total,
					}
					// Call: callback(result, error_code, error_message)
					ret, err := callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
					if err != nil {
						return nil, err
					}
					return ret.Export(), nil
				}
			}
			return nil, nil
		},
		// KVS.Set — persist a key-value pair in the device state
		"kvs.set": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			paramsObj := params.ToObject(vm)
			key := paramsObj.Get("key").String()
			value := paramsObj.Get("value").Export()
			// KVS values are always stored as strings on real Shelly devices
			deviceState.SetKVSValue(key, fmt.Sprintf("%v", value))

			// Trigger auto-save if callback is set
			if deviceState.OnModified != nil {
				deviceState.OnModified()
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{"etag": "test", "rev": 1}
					callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Schedule.List — return all tracked schedules
		"schedule.list": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{
						"jobs": deviceState.ScheduleJobs(),
					}
					callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Schedule.Create — store a new schedule, return its assigned ID
		"schedule.create": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			job, _ := params.Export().(map[string]interface{})
			if job == nil {
				job = make(map[string]interface{})
			}
			id := deviceState.AddSchedule(job)

			// Also persist in ComponentStatus as schedule:N component
			if deviceState.ComponentStatus != nil {
				key := fmt.Sprintf("schedule:%d", id)
				deviceState.SetComponentStatusValue(key, map[string]interface{}{
					"id":       id,
					"enable":   job["enable"],
					"timespec": job["timespec"],
					"calls":    job["calls"],
				})
			}

			// Trigger auto-save if callback is set
			if deviceState.OnModified != nil {
				deviceState.OnModified()
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{"id": id}
					callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Schedule.Update — merge the given fields into an existing job.
		// https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/Schedule#scheduleupdate
		// Without this, Shelly.call('Schedule.Update', ...) fell through to the
		// unknown-method path: the callback fired with a null result and the
		// job was never modified, so a script that rewrites its own schedule
		// (pool-pump.js updateScheduleMode) appeared to succeed while
		// Schedule.List kept returning the old window — see #441.
		"schedule.update": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			paramsObj := params.ToObject(vm)
			id := int(paramsObj.Get("id").ToInteger())
			updates, _ := params.Export().(map[string]interface{})

			// Merge under the write lock. Iterating ScheduleJobs() here would
			// mutate copies and silently lose the update.
			updated, found := deviceState.UpdateSchedule(id, updates)

			if !found {
				if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
					if callable, ok := goja.AssertFunction(callback); ok {
						callable(goja.Undefined(), goja.Null(), vm.ToValue(-105),
							vm.ToValue(fmt.Sprintf("no schedule with id %d", id)), userdata)
					}
				}
				return nil, nil
			}

			// Keep the schedule:N component view in step with the job, the
			// same way Schedule.Create does.
			if deviceState.ComponentStatus != nil {
				deviceState.SetComponentStatusValue(fmt.Sprintf("schedule:%d", id), map[string]interface{}{
					"id":       id,
					"enable":   updated["enable"],
					"timespec": updated["timespec"],
					"calls":    updated["calls"],
				})
			}

			if deviceState.OnModified != nil {
				deviceState.OnModified()
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{"rev": 1}
					callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Schedule.Delete — remove a schedule by ID
		"schedule.delete": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			paramsObj := params.ToObject(vm)
			id := int(paramsObj.Get("id").ToInteger())
			deviceState.DeleteSchedule(id)

			// Also remove from ComponentStatus
			if deviceState.ComponentStatus != nil {
				key := fmt.Sprintf("schedule:%d", id)
				deviceState.DeleteComponentStatusValue(key)
			}

			// Trigger auto-save if callback is set
			if deviceState.OnModified != nil {
				deviceState.OnModified()
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					callable(goja.Undefined(), vm.ToValue(true), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Switch.Set — update ComponentStatus and call callback
		"switch.set": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			paramsObj := params.ToObject(vm)
			id := int(paramsObj.Get("id").ToInteger())
			on := paramsObj.Get("on").ToBoolean()

			// Test hook (PR #479 review finding 4): a test can arm this id to
			// fail via DeviceState.FailSwitchSet, to reproduce a real relay
			// that doesn't actually respond to the command. Checked before any
			// state mutation, so a failed call has no side effect — matching a
			// real device where the switch never moved.
			if code, message, failed := deviceState.SwitchSetFailure(id); failed {
				if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
					if callable, ok := goja.AssertFunction(callback); ok {
						callable(goja.Undefined(), goja.Null(), vm.ToValue(code), vm.ToValue(message), userdata)
					}
				}
				return nil, nil
			}

			key := fmt.Sprintf("switch:%d", id)
			if deviceState.ComponentStatus != nil {
				// Mutate in place under the lock; a read-then-modify via
				// ComponentStatusValue would only change the returned copy.
				if !deviceState.SetComponentStatusField(key, "output", on) {
					deviceState.SetComponentStatusValue(key, map[string]interface{}{"id": id, "output": on})
				}
			}

			// Trigger auto-save if callback is set
			if deviceState.OnModified != nil {
				deviceState.OnModified()
			}

			// #450: if a test armed a nested event (DeviceState.pendingNestedEvent),
			// deliver it to the script's event handlers now — synchronously,
			// nested inside this very Switch.Set call and BEFORE its own
			// callback fires. This reproduces a real device's ability to
			// dispatch a fresh system event while a previous RPC's native
			// completion handler is still on the stack, which the ordinary
			// event loop (a Go `select` over EventInjector) cannot: that loop
			// only ever dequeues the next event after the previous handler has
			// fully returned. See DeviceState.pendingNestedEvent for the full
			// rationale.
			if nested, ok := deviceState.TakePendingNestedEvent(); ok {
				if err := eh.Handle(ctx, vm, nested); err != nil {
					log.Error(err, "Nested event dispatch failed (#450 test hook)")
				}
			}

			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					result := map[string]interface{}{"id": id, "output": on}
					callable(goja.Undefined(), vm.ToValue(result), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Input.SetConfig — acknowledge component rename, no state needed
		"input.setconfig": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					callable(goja.Undefined(), vm.ToValue(true), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// Switch.SetConfig — acknowledge component rename, no state needed
		"switch.setconfig": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
				if callable, ok := goja.AssertFunction(callback); ok {
					callable(goja.Undefined(), vm.ToValue(true), vm.ToValue(0), goja.Null(), userdata)
				}
			}
			return nil, nil
		},

		// http.get emulates https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/HTTP#httpget
		// params: { url: string, timeout: number }.
		//
		// #479-buttoncycles-ci: on real firmware, HTTP.GET is asynchronous --
		// it never blocks the script's OTHER event processing (timers, button
		// presses, switch RPCs) while the request is in flight; only the
		// script's own callback waits for it. The previous implementation here
		// called http.DefaultClient.Do() SYNCHRONOUSLY on the same goroutine
		// that runs the whole script's single-threaded event loop
		// (RunWithDeviceState's reflect.Select loop), so a slow or unreachable
		// real network endpoint (e.g. pool-pump.js's daily forecast fetch to
		// api.open-meteo.com, queued onto the exact same TASK_QUEUE as the
		// button-cycle reconciler) stalled EVERYTHING else the script was
		// doing for up to the full request timeout. Confirmed by direct local
		// reproduction: inserting an artificial delay at the top of this
		// function reproduced TestPoolPump_ButtonCyclesPro3's CI-only failure
		// byte-for-byte (same assertion, same ~19.85s duration) -- see
		// /Users/fix/campaign-401/dev-479-buttoncycles-progress.md.
		//
		// Fixed the same way Timer.set/MQTT.subscribe already handle
		// long-lived async work in this file: the actual request runs on its
		// own goroutine and delivers its result back through the shared event
		// loop as a one-shot `handler`, exactly like a one-shot Timer.set(...,
		// false, ...). The calling goroutine (the VM's) is never blocked.
		"http.get": func(vm *goja.Runtime, method string, params goja.Value, callback goja.Value, userdata goja.Value) (interface{}, error) {
			paramsObj := params.ToObject(vm)
			url := paramsObj.Get("url").String()
			timeout := int(paramsObj.Get("timeout").ToInteger())

			if goja.IsUndefined(callback) || goja.IsNull(callback) {
				// Nothing to deliver the result to -- do not bother making the
				// request at all (the old code made it anyway and discarded
				// the result).
				return nil, nil
			}
			callable, ok := goja.AssertFunction(callback)
			if !ok {
				return nil, nil
			}

			h := newHTTPGetHandler(ctx, url, timeout, callable, userdata)
			*handlers = append(*handlers, h)
			return nil, nil
		},
	}
}

// Actual implementation for MQTT.subscribe <https://shelly-api-docs.shelly.cloud/gen2/Scripts/ShellyScriptLanguageFeatures#mqttsubscribe>
// MQTT.subscribe(topic, callback) - callback receives (topic, message)

func mqttSubscribe(ctx context.Context, mc mqtt.Client, vm *goja.Runtime, topic string, callback goja.Value) (handler, error) {
	if !goja.IsUndefined(callback) && !goja.IsNull(callback) {
		if callable, ok := goja.AssertFunction(callback); ok {
			in, err := mc.Subscribe(ctx, topic, 8, "shelly/script")
			if err != nil {
				return nil, err
			}
			return &mqttHandler{
				topic:    topic,
				input:    in,
				callable: callable,
				closed:   make(chan struct{}),
			}, nil
		}
	}
	return nil, nil
}

type mqttHandler struct {
	topic    string
	input    <-chan []byte
	callable goja.Callable
	closed   chan struct{}
}

func (mh *mqttHandler) Wait() <-chan []byte {
	// Return the closed channel if handler is closed, otherwise return input
	select {
	case <-mh.closed:
		// Return a closed channel
		ch := make(chan []byte)
		close(ch)
		return ch
	default:
		return mh.input
	}
}

func (mh *mqttHandler) Close() {
	select {
	case <-mh.closed:
		// Already closed
		return
	default:
		close(mh.closed)
	}
}

func (mh *mqttHandler) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	log, err := logr.FromContext(ctx)
	if err != nil {
		return err
	}
	// Call: callback(topic, message) - 2 parameters per Shelly API docs
	log.Info("MQTT callback", "topic", mh.topic, "msg", string(msg))
	_, err = mh.callable(goja.Undefined(), vm.ToValue(mh.topic), vm.ToValue(string(msg)))
	if err != nil {
		log.Error(err, "MQTT callback", "topic", mh.topic, "error", err)
		return err
	}
	return nil
}

// httpGetHandler delivers an HTTP.GET result back through the script's
// single-threaded event loop without ever blocking it (#479-buttoncycles-ci
// -- see the long comment on the "http.get" method entry above). The actual
// request runs on its own goroutine (run()); Handle() -- which touches the
// goja VM and so must only ever be called from the event loop's own
// goroutine -- reads the fields run() wrote only after receiving on ch,
// which is what makes reading them from Handle() race-free (the channel
// send/receive is the memory barrier).
//
// One-shot, exactly like a non-repeating Timer.set(...): sends a single
// value then closes ch, so the event loop's normal "channel closed, remove
// handler" path (run.go's main loop) cleans it up after Handle() runs once.
type httpGetHandler struct {
	callable goja.Callable
	userdata goja.Value
	ch       chan []byte

	// Written by run() before it sends on ch; read by Handle() after it
	// receives from ch. Never accessed concurrently.
	result  map[string]interface{}
	hasErr  bool
	errCode int
	errMsg  string
}

func newHTTPGetHandler(ctx context.Context, url string, timeoutSec int, callable goja.Callable, userdata goja.Value) *httpGetHandler {
	h := &httpGetHandler{
		callable: callable,
		userdata: userdata,
		ch:       make(chan []byte, 1),
	}
	go h.run(ctx, url, timeoutSec)
	return h
}

func (h *httpGetHandler) run(parent context.Context, url string, timeoutSec int) {
	// Bounded by the RPC's own `timeout` param, same as before, but also
	// cancelled early if the script's context ends (e.g. the test finishes)
	// so this goroutine never outlives its script.
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	body, headers, status, err := doHTTPGet(ctx, url)
	if err != nil {
		h.hasErr = true
		h.errCode = -1
		h.errMsg = err.Error()
	} else {
		h.result = map[string]interface{}{
			"body":    body,
			"headers": headers,
			"status":  status,
		}
	}

	h.ch <- []byte{}
	close(h.ch)
}

func doHTTPGet(ctx context.Context, url string) (body string, headers map[string]string, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, 0, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", nil, 0, err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, 0, err
	}

	headers = make(map[string]string)
	for k, v := range resp.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}

	return string(bodyBytes), headers, resp.StatusCode, nil
}

func (h *httpGetHandler) Wait() <-chan []byte {
	return h.ch
}

func (h *httpGetHandler) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	log, err := logr.FromContext(ctx)
	if err != nil {
		return err
	}

	var resultVal, errCodeVal, errMsgVal goja.Value
	if h.hasErr {
		log.Info("HTTP.GET callback", "error_code", h.errCode, "error_message", h.errMsg)
		resultVal = goja.Null()
		errCodeVal = vm.ToValue(h.errCode)
		errMsgVal = vm.ToValue(h.errMsg)
	} else {
		log.Info("HTTP.GET callback", "status", h.result["status"])
		resultVal = vm.ToValue(h.result)
		errCodeVal = vm.ToValue(0)
		errMsgVal = goja.Null()
	}

	// Call: callback(result, error_code, error_message, userdata)
	_, err = h.callable(goja.Undefined(), resultVal, errCodeVal, errMsgVal, h.userdata)
	return err
}

// Timer handler implementation
type timerHandler struct {
	handle    int
	period    time.Duration
	repeat    bool
	callable  goja.Callable
	userdata  goja.Value
	vm        *goja.Runtime
	ticker    *time.Ticker
	timer     *time.Timer
	startTime time.Time
	nextFire  time.Time
	// stopped is written by Close() on the owning goroutine and read by the
	// goroutines Wait() spawns, so it must be atomic: as a plain bool it is a
	// data race that -race reports (enabled by default since #454) and that can
	// in principle miss a stop entirely.
	stopped atomic.Bool
	ch      chan []byte // cached channel, created once in Wait()
}

func (th *timerHandler) Wait() <-chan []byte {
	// Return cached channel if already started
	if th.ch != nil {
		return th.ch
	}

	th.ch = make(chan []byte)

	if th.repeat {
		// Periodic timer
		th.ticker = time.NewTicker(th.period)
		th.nextFire = time.Now().Add(th.period)
		go func() {
			for range th.ticker.C {
				if th.stopped.Load() {
					break
				}
				th.nextFire = time.Now().Add(th.period)
				th.ch <- []byte{} // Signal to fire callback
			}
			close(th.ch)
		}()
	} else {
		// One-shot timer
		// Treat 0ms as 1ms to ensure event loop is ready
		period := th.period
		if period == 0 {
			period = 1 * time.Millisecond
		}
		th.timer = time.NewTimer(period)
		th.nextFire = time.Now().Add(period)
		go func() {
			<-th.timer.C
			if !th.stopped.Load() {
				th.ch <- []byte{} // Signal to fire callback
			}
			close(th.ch)
		}()
	}

	return th.ch
}

func (th *timerHandler) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	log, err := logr.FromContext(ctx)
	if err != nil {
		return err
	}

	log.V(2).Info("Timer callback", "handle", th.handle, "repeat", th.repeat)

	// Call the callback with userdata
	_, err = th.callable(goja.Undefined(), th.userdata)
	if err != nil {
		log.Error(err, "Timer callback failed", "handle", th.handle)
		return err
	}

	return nil
}

func (th *timerHandler) Stop() {
	th.stopped.Store(true)
	if th.ticker != nil {
		th.ticker.Stop()
	}
	if th.timer != nil {
		th.timer.Stop()
	}
}

type shellyEventHandler struct {
	callback goja.Callable
	userdata goja.Value
}

func (seh *shellyEventHandler) Wait() <-chan []byte {
	ch := make(chan []byte)
	return ch
}

func (seh *shellyEventHandler) Handle(ctx context.Context, vm *goja.Runtime, msg []byte) error {
	log, err := logr.FromContext(ctx)
	if err != nil {
		return err
	}
	// Call: callback(result, error_code, error_message)
	log.Info("Event callback", "msg", string(msg))
	_, err = seh.callback(goja.Undefined(), vm.ToValue(string(msg)), vm.ToValue(0), goja.Null(), seh.userdata)
	if err != nil {
		log.Error(err, "Event callback", "error", err)
		return err
	}
	return nil
}
