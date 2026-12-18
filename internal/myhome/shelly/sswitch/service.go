package sswitch

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/pkg/shelly"
	"github.com/asnowfix/home-automation/pkg/shelly/kvs"
	pkgshelly "github.com/asnowfix/home-automation/pkg/shelly/shelly"
	pkgsswitch "github.com/asnowfix/home-automation/pkg/shelly/sswitch"
	"github.com/asnowfix/home-automation/pkg/shelly/types"
	"strconv"

	"github.com/go-logr/logr"
)

// DeviceProvider interface for getting devices
type DeviceProvider interface {
	GetDeviceByAny(ctx context.Context, identifier string) (*myhome.Device, error)
	GetShellyDevice(ctx context.Context, device *myhome.Device) (*shelly.Device, error)
}

// Service handles switch RPC methods
type Service struct {
	log      logr.Logger
	provider DeviceProvider
}

// NewService creates a new switch service
func NewService(log logr.Logger, provider DeviceProvider) *Service {
	return &Service{
		log:      log.WithName("Switch"),
		provider: provider,
	}
}

// paramsOf accepts either a *T (what RPC over MQTT decodes into) or a T (what
// an in-process caller may hand over) and reports anything else as an error
// instead of panicking: a bad type from the web UI must not kill the request (#809).
func paramsOf[T any](in any) (*T, error) {
	switch p := in.(type) {
	case *T:
		if p == nil {
			return nil, fmt.Errorf("nil %T parameters", p)
		}
		return p, nil
	case T:
		return &p, nil
	}
	return nil, fmt.Errorf("invalid parameters: got %T, want %T or *%T", in, *new(T), *new(T))
}

// RegisterHandlers registers the switch RPC handlers
func (s *Service) RegisterHandlers() {
	myhome.RegisterMethodHandler(myhome.SwitchToggle, func(ctx context.Context, in any) (any, error) {
		p, err := paramsOf[myhome.SwitchParams](in)
		if err != nil {
			return nil, err
		}
		return s.HandleToggle(ctx, p)
	})
	myhome.RegisterMethodHandler(myhome.SwitchOn, func(ctx context.Context, in any) (any, error) {
		p, err := paramsOf[myhome.SwitchParams](in)
		if err != nil {
			return nil, err
		}
		return s.HandleOn(ctx, p)
	})
	myhome.RegisterMethodHandler(myhome.SwitchOff, func(ctx context.Context, in any) (any, error) {
		p, err := paramsOf[myhome.SwitchParams](in)
		if err != nil {
			return nil, err
		}
		return s.HandleOff(ctx, p)
	})
	myhome.RegisterMethodHandler(myhome.SwitchStatus, func(ctx context.Context, in any) (any, error) {
		p, err := paramsOf[myhome.SwitchParams](in)
		if err != nil {
			return nil, err
		}
		return s.HandleStatus(ctx, p)
	})
	myhome.RegisterMethodHandler(myhome.SwitchAll, func(ctx context.Context, in any) (any, error) {
		p, err := paramsOf[myhome.SwitchAllParams](in)
		if err != nil {
			return nil, err
		}
		return s.HandleAll(ctx, p)
	})
}

// HandleToggle handles switch.toggle RPC method
func (s *Service) HandleToggle(ctx context.Context, params *myhome.SwitchParams) (*myhome.SwitchResult, error) {
	device, sd, err := s.getDevice(ctx, params.Identifier)
	if err != nil {
		return nil, err
	}

	on := OnValue(ctx, s.log, sd, params.SwitchId)

	result, err := pkgsswitch.Toggle(ctx, sd, types.ChannelDefault, params.SwitchId)
	if err != nil {
		return nil, err
	}

	return s.returnStatus(ctx, s.log.WithName("Toggle"), device, params.SwitchId, on, !result.WasOn)
}

// HandleOn handles switch.on RPC method
func (s *Service) HandleOn(ctx context.Context, params *myhome.SwitchParams) (*myhome.SwitchResult, error) {
	device, sd, err := s.getDevice(ctx, params.Identifier)
	if err != nil {
		return nil, err
	}

	on := OnValue(ctx, s.log, sd, params.SwitchId)

	_, err = pkgsswitch.Set(ctx, sd, types.ChannelDefault, params.SwitchId, true)
	if err != nil {
		return nil, fmt.Errorf("failed to turn on switch on device %s: %w", sd.Id(), err)
	}

	return s.returnStatus(ctx, s.log.WithName("On"), device, params.SwitchId, on, true)
}

// HandleOff handles switch.off RPC method
func (s *Service) HandleOff(ctx context.Context, params *myhome.SwitchParams) (*myhome.SwitchResult, error) {
	device, sd, err := s.getDevice(ctx, params.Identifier)
	if err != nil {
		return nil, err
	}

	on := OnValue(ctx, s.log, sd, params.SwitchId)

	_, err = pkgsswitch.Set(ctx, sd, types.ChannelDefault, params.SwitchId, false)
	if err != nil {
		return nil, fmt.Errorf("failed to turn off switch on device %s: %w", sd.Id(), err)
	}

	return s.returnStatus(ctx, s.log.WithName("Off"), device, params.SwitchId, on, false)
}

// HandleStatus handles switch.status RPC method
func (s *Service) HandleStatus(ctx context.Context, params *myhome.SwitchParams) (*myhome.SwitchResult, error) {
	device, sd, err := s.getDevice(ctx, params.Identifier)
	if err != nil {
		return nil, err
	}

	status, err := pkgsswitch.GetStatus(ctx, sd, types.ChannelDefault, params.SwitchId)
	if err != nil {
		return nil, fmt.Errorf("failed to get switch status on device %s: %w", sd.Id(), err)
	}

	on := OnValue(ctx, s.log, sd, params.SwitchId)

	return s.returnStatus(ctx, s.log.WithName("Status"), device, params.SwitchId, on, status.Output)
}

// HandleAll handles switch.all RPC method
func (s *Service) HandleAll(ctx context.Context, params *myhome.SwitchAllParams) (*myhome.SwitchAllResult, error) {
	device, sd, err := s.getDevice(ctx, params.Identifier)
	if err != nil {
		return nil, err
	}

	switches, err := pkgshelly.GetSwitchesSummary(ctx, sd)
	if err != nil {
		return nil, fmt.Errorf("failed to get switches summary on device %s: %w", sd.Id(), err)
	}

	return &myhome.SwitchAllResult{
		DeviceID:   device.Id(),
		DeviceName: device.Name(),
		Switches:   switches,
	}, nil
}

func (s *Service) getDevice(ctx context.Context, identifier string) (*myhome.Device, *shelly.Device, error) {
	device, err := s.provider.GetDeviceByAny(ctx, identifier)
	if err != nil {
		return nil, nil, fmt.Errorf("device not found: %w", err)
	}

	sd, err := s.provider.GetShellyDevice(ctx, device)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get shelly device: %w", err)
	}

	// Ensure device has a communication channel ready
	// For devices without IP, MQTT must be initialized
	if !sd.IsMqttReady() && !sd.IsHttpReady() {
		// Refresh will initialize MQTT if needed
		_, refreshErr := sd.Refresh(ctx, types.ChannelDefault)
		if refreshErr != nil {
			s.log.Error(refreshErr, "Failed to refresh device (MQTT init)", "device_id", device.Id())
			// Continue anyway - the CallE will fail with a better error if channel is still not ready
		}
	}

	return device, sd, nil
}

func (s *Service) returnStatus(_ context.Context, log logr.Logger, device *myhome.Device, switchId int, on bool, newState bool) (*myhome.SwitchResult, error) {
	sr := myhome.SwitchResult{
		DeviceID:   device.Id(),
		DeviceName: device.Name(),
		SwitchId:   switchId,
		On:         newState == on,
	}
	log.Info("New state", "switch", sr, "on", on)
	return &sr, nil
}

// OnValue checks the normally-closed KVS key to determine the raw Output value
// that represents "on" for the given switch (true unless the switch is
// configured normally-closed via KVS).
func OnValue(ctx context.Context, log logr.Logger, sd *shelly.Device, switchId int) bool {
	kv, err := kvs.GetValue(ctx, log, types.ChannelDefault, sd, string(myhome.NormallyClosedKey))
	if err != nil {
		log.Info("Unable to get value", "key", string(myhome.NormallyClosedKey), "reason", err)
		return true
	}
	on, ok := parseOn(kv.Value, switchId)
	if !ok {
		log.Info("Unparsable value", "key", string(myhome.NormallyClosedKey), "value", kv.Value)
		return true
	}
	return on
}

// OnValueCached is OnValue for request paths: it reads only what a previous
// OnValue/PrimeOnValue stored and never calls the device. known is false when
// the polarity has not been resolved yet (or was invalidated by a kvs_rev
// change); a key the device reports absent is known, and means "true".
func OnValueCached(deviceId string, switchId int) (on bool, known bool) {
	return onValueCached(deviceId, switchId, true)
}

// HeaterOnValueCached is OnValueCached for a device running heater.js, which
// treats a missing normally-closed key as true (its CONFIG default), so the
// relay's "on" value is false there. Reads only the cache, never the device.
func HeaterOnValueCached(deviceId string) (on bool, known bool) {
	return onValueCached(deviceId, 0, false)
}

// onValueCached implements both; absentOn is the "on" value for a key the
// device reported absent.
func onValueCached(deviceId string, switchId int, absentOn bool) (on bool, known bool) {
	kv, state := kvs.Peek(deviceId, string(myhome.NormallyClosedKey))
	switch state {
	case kvs.PeekAbsent:
		return absentOn, true
	case kvs.PeekFound:
		return parseOn(kv.Value, switchId)
	}
	return false, false
}

// PrimeOnValue resolves a device's switch polarity (one KVS read, shared by all
// its switches) so that OnValueCached can answer later. It contacts the device:
// call it from refresh paths only, never while rendering.
func PrimeOnValue(ctx context.Context, log logr.Logger, sd *shelly.Device) {
	_, _ = kvs.GetValue(ctx, log, types.ChannelDefault, sd, string(myhome.NormallyClosedKey))
}

// parseOn decides the switch's logical "on" value from the raw normally-closed
// KVS string: either a single bool ("true"/"false"), which applies to switch 0,
// or a JSON array of bools indexed by switchId. "on" is the negation of the flag.
// ok is false when the value cannot be interpreted for this switch (not a bool
// nor an array, or switchId out of range); it never panics.
func parseOn(value string, switchId int) (on bool, ok bool) {
	if switchId == 0 {
		if nc, err := strconv.ParseBool(value); err == nil {
			return !nc, true
		}
	}
	var ncs []bool
	if json.Unmarshal([]byte(value), &ncs) != nil || switchId < 0 || switchId >= len(ncs) {
		return false, false
	}
	return !ncs[switchId], true
}
