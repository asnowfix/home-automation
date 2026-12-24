package follow

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/asnowfix/home-automation/hlog"
	mhblu "github.com/asnowfix/home-automation/internal/myhome/blu"
	mhscript "github.com/asnowfix/home-automation/internal/myhome/shelly/script"
	"github.com/asnowfix/home-automation/internal/myhome"
	"github.com/asnowfix/home-automation/myhome/ctl/options"
	"github.com/asnowfix/home-automation/pkg/devices"
	"github.com/asnowfix/home-automation/pkg/shelly"
	"github.com/asnowfix/home-automation/pkg/shelly/kvs"
	"github.com/asnowfix/home-automation/pkg/shelly/types"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
)

var (
	bluFlagAutoOff    int
	bluFlagIllumMin   string
	bluFlagIllumMax   string
	bluFlagSwitchID   string
	bluFlagNextSwitch string
)

// parseIlluminanceValue converts a flag value to the lux number written to KVS.
// It returns nil for an empty value (no bound), and never returns a string:
// blu-listener.js only applies numeric bounds. Percentages need #249.
func parseIlluminanceValue(value string) (any, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if strings.HasSuffix(value, "%") {
		return nil, fmt.Errorf("percentages are not supported until #249, give a lux number instead of %q", value)
	}

	// Try to parse as integer first, then float
	if intVal, err := strconv.Atoi(value); err == nil {
		return intVal, nil
	}
	floatVal, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(floatVal) || math.IsInf(floatVal, 0) {
		return nil, fmt.Errorf("invalid illuminance value: %q (must be a finite lux number)", value)
	}
	return floatVal, nil
}

var Cmd = &cobra.Command{
	Use:   "follow <follower-device> [blu-device]",
	Short: "Configure Shelly device to follow a Shelly BLU device, or list followed BLU devices",
	Long: `Configure Shelly device to follow a Shelly BLU device with illuminance-based triggering.

When called with only <follower-device>, lists the currently followed BLU devices.
When called with "-" as the first argument and a <blu-device>, lists all Shelly devices following that BLU device.
When called with both <follower-device> and <blu-device>, configures the follow relationship.

The <blu-device> can be specified as:
- MAC address: "e8:e0:7e:a6:0c:6f", "E8E07EA60C6F", "e8-e0-7e-a6-0c-6f"
- Device ID: "shellyblu-e8e07ea60c6f"
- Device name: "motion-sensor-hallway"

Illuminance bounds are lux numbers (e.g. 10, 50.5). Percentages are not
supported until #249.

Without --illuminance-max there is no upper light limit. Each call replaces the
whole follow entry, so a limit set earlier is removed unless it is given again.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Scenario 1: List followed BLU devices on a specific device
		if len(args) == 1 {
			return listFollowedBluDevices(cmd.Context(), args[0])
		}

		// Scenario 2: List all devices following a given BLU device
		if args[0] == "-" || args[0] == "*" {
			mac, err := mhblu.ResolveMac(cmd.Context(), args[1])
			if err != nil {
				return fmt.Errorf("failed to resolve BLU device %q: %w", args[1], err)
			}
			return listDevicesFollowingBlu(cmd.Context(), mac)
		}

		// Scenario 3: Configure a device to follow a BLU MAC
		return configureBluFollow(cmd, args[0], args[1])
	},
}

func init() {
	// Defaults: auto_off=300s, no illuminance bounds, switch_id=switch:0
	Cmd.Flags().IntVar(&bluFlagAutoOff, "auto-off", 300, "Seconds before auto turning off (default 300)")
	Cmd.Flags().StringVar(&bluFlagIllumMin, "illuminance-min", "", "Minimum illuminance in lux to trigger (default: no lower limit)")
	Cmd.Flags().StringVar(&bluFlagIllumMax, "illuminance-max", "", "Maximum illuminance in lux to trigger (default: no upper limit)")
	Cmd.Flags().StringVar(&bluFlagSwitchID, "switch-id", "switch:0", "Switch ID to operate, e.g. switch:0")
	Cmd.Flags().StringVar(&bluFlagNextSwitch, "next-switch", "", "Optional next switch ID to turn on after auto-off (unset by default)")
}

// configureBluFollow configures a Shelly device to follow a BLU device
func configureBluFollow(cmd *cobra.Command, followerDevice, bluDevice string) error {
	mac, err := mhblu.ResolveMac(cmd.Context(), bluDevice)
	if err != nil {
		return fmt.Errorf("failed to resolve BLU device %q: %w", bluDevice, err)
	}

	payload, err := buildBluFollowPayload(bluFollowOptions{
		switchID:      bluFlagSwitchID,
		autoOff:       bluFlagAutoOff,
		illumMin:      bluFlagIllumMin,
		illumMax:      bluFlagIllumMax,
		nextSwitch:    bluFlagNextSwitch,
		nextSwitchSet: cmd.Flags().Changed("next-switch"),
	})
	if err != nil {
		return err
	}

	valueBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}
	kvKey := "follow/shelly-blu/" + mac

	// Set KVS configuration
	_, err = myhome.Foreach(cmd.Context(), hlog.Logger, followerDevice, options.Via, doSetKVS, []string{kvKey, string(valueBytes)})
	if err != nil {
		return err
	}

	if notice := noUpperLimitNotice(payload); notice != "" {
		fmt.Println(notice)
	}

	// Upload and start the blu-listener.js script
	fmt.Printf("\nUploading blu-listener.js script...\n")
	longCtx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
	defer cancel()
	_, err = myhome.Foreach(longCtx, hlog.Logger, followerDevice, options.Via, uploadScript, []string{"blu-listener.js"})
	if err != nil {
		return fmt.Errorf("failed to upload script: %w", err)
	}

	return nil
}

// listDevicesFollowingBlu lists all Shelly devices that follow the given BLU MAC address
func listDevicesFollowingBlu(ctx context.Context, mac string) error {
	log := hlog.Logger
	kvKey := "follow/shelly-blu/" + mac

	// Query all known Shelly devices using "*" wildcard
	_, err := myhome.Foreach(ctx, log, "*", options.Via, func(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
		sd, ok := device.(*shelly.Device)
		if !ok {
			return nil, nil // Skip non-Shelly devices
		}

		// Check if this device has the specific BLU MAC in KVS
		resp, err := kvs.GetValue(ctx, log, via, sd, kvKey)
		if err != nil {
			// Key not found means this device doesn't follow the BLU MAC
			return nil, nil
		}

		fmt.Printf("%s: %s\n", sd.Name(), resp.Value)
		return nil, nil
	}, []string{})
	return err
}

// doSetKVS is a helper function for setting KVS entries on Shelly devices
func doSetKVS(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
	sd, ok := device.(*shelly.Device)
	if !ok {
		return nil, fmt.Errorf("device is not a Shelly: %T %v", device, device)
	}
	key := args[0]
	value := args[1]
	log.Info("Setting follow config", "key", key, "value", value, "device", sd.Id())
	return kvs.SetKeyValue(ctx, log, via, sd, key, value)
}

// doDeleteKVS is a helper function for deleting KVS entries on Shelly devices
func doDeleteKVS(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
	sd, ok := device.(*shelly.Device)
	if !ok {
		return nil, fmt.Errorf("device is not a Shelly: %T %v", device, device)
	}
	key := args[0]
	log.Info("Deleting follow config", "key", key, "device", sd.Id())
	return kvs.DeleteKey(ctx, log, via, sd, key)
}

// uploadScript is a helper function to upload and start scripts on Shelly devices
func uploadScript(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
	sd, ok := device.(*shelly.Device)
	if !ok {
		return nil, fmt.Errorf("device is not a Shelly: %T %v", device, device)
	}
	scriptName := args[0]
	fmt.Printf(". Uploading %s to %s...\n", scriptName, sd.Name())

	// Upload with version tracking using shared function (minify=true, force=false)
	id, err := mhscript.UploadNamedScript(ctx, log, via, sd, scriptName, true, false)
	if err != nil {
		fmt.Printf("✗ %v\n", err)
		return nil, err
	}
	fmt.Printf("✓ Successfully uploaded %s to %s (id: %d)\n", scriptName, sd.Name(), id)
	return id, nil
}

// deleteScript is a helper function to stop and delete scripts on Shelly devices
func deleteScript(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
	sd, ok := device.(*shelly.Device)
	if !ok {
		return nil, fmt.Errorf("device is not a Shelly: %T %v", device, device)
	}
	scriptName := args[0]
	fmt.Printf(". Removing %s from %s...\n", scriptName, sd.Name())
	out, err := mhscript.DeleteWithVersion(ctx, log, via, sd, scriptName)
	if err != nil {
		fmt.Printf("✗ %v\n", err)
		return nil, err
	}
	fmt.Printf("✓ Successfully removed %s from %s\n", scriptName, sd.Name())
	return out, nil
}

var UnfollowCmd = &cobra.Command{
	Use:   "unfollow <follower-device> <blu-device>",
	Short: "Remove BLU follow configuration and blu-listener script",
	Long: `Remove follow configuration between a Shelly device and a BLU device.

Deletes the KVS key that configures the follow relationship and stops/deletes
the blu-listener.js script from the follower device.

The <blu-device> can be specified as:
- MAC address: "e8:e0:7e:a6:0c:6f", "E8E07EA60C6F", "e8-e0-7e-a6-0c-6f"
- Device ID: "shellyblu-e8e07ea60c6f"
- Device name: "motion-sensor-hallway"

Examples:
  myhome ctl blu unfollow hallway-light motion-sensor-hallway`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		followerDevice := args[0]
		bluDevice := args[1]

		mac, err := mhblu.ResolveMac(cmd.Context(), bluDevice)
		if err != nil {
			return fmt.Errorf("failed to resolve BLU device %q: %w", bluDevice, err)
		}

		kvKey := "follow/shelly-blu/" + mac

		_, err = myhome.Foreach(cmd.Context(), hlog.Logger, followerDevice, options.Via, doDeleteKVS, []string{kvKey})
		if err != nil {
			return err
		}

		fmt.Printf("\nRemoving blu-listener.js script...\n")
		_, err = myhome.Foreach(cmd.Context(), hlog.Logger, followerDevice, options.Via, deleteScript, []string{"blu-listener.js"})
		if err != nil {
			return fmt.Errorf("failed to remove script: %w", err)
		}

		return nil
	},
}

// listFollowedBluDevices lists the BLU devices followed by the specified follower device
func listFollowedBluDevices(ctx context.Context, followerDevice string) error {
	log := hlog.Logger
	_, err := myhome.Foreach(ctx, log, followerDevice, options.Via, func(ctx context.Context, log logr.Logger, via types.Channel, device devices.Device, args []string) (any, error) {
		sd, ok := device.(*shelly.Device)
		if !ok {
			return nil, fmt.Errorf("device is not a Shelly: %T %v", device, device)
		}

		// List all KVS keys matching follow/shelly-blu/*
		resp, err := kvs.GetManyValues(ctx, log, via, sd, "follow/shelly-blu/*")
		if err != nil {
			return nil, fmt.Errorf("failed to list followed BLU devices: %w", err)
		}

		if len(resp.Items) == 0 {
			fmt.Printf("No followed BLU devices on %s\n", sd.Name())
			return nil, nil
		}

		fmt.Printf("Followed BLU devices on %s:\n", sd.Name())
		for key, value := range resp.Items {
			// Extract MAC from key (follow/shelly-blu/<mac>)
			mac := strings.TrimPrefix(key, "follow/shelly-blu/")
			fmt.Printf("  %s: %v\n", mac, value)
		}
		return nil, nil
	}, []string{})
	return err
}

type bluFollowOptions struct {
	switchID      string
	autoOff       int
	illumMin      string
	illumMax      string
	nextSwitch    string
	nextSwitchSet bool
}

// buildBluFollowPayload constructs the KVS payload for blu-listener.js.
// An illuminance bound is written only when a value is given.
func buildBluFollowPayload(opts bluFollowOptions) (map[string]any, error) {
	illumMin, err := parseIlluminanceValue(opts.illumMin)
	if err != nil {
		return nil, fmt.Errorf("invalid illuminance-min: %w", err)
	}
	illumMax, err := parseIlluminanceValue(opts.illumMax)
	if err != nil {
		return nil, fmt.Errorf("invalid illuminance-max: %w", err)
	}

	payload := map[string]any{
		"switch_id": opts.switchID,
		"auto_off":  opts.autoOff,
	}

	if illumMin != nil {
		payload["illuminance_min"] = illumMin
	}
	// No default upper limit: pending an owner decision (#986).
	if illumMax != nil {
		payload["illuminance_max"] = illumMax
	}

	if opts.nextSwitchSet && strings.TrimSpace(opts.nextSwitch) != "" {
		payload["next_switch"] = opts.nextSwitch
	}

	return payload, nil
}

// noUpperLimitNotice tells the user that the entry just written has no
// illuminance_max, or returns "" when it has one.
func noUpperLimitNotice(payload map[string]any) string {
	if _, ok := payload["illuminance_max"]; ok {
		return ""
	}
	brightness := "at any brightness"
	if min, ok := payload["illuminance_min"]; ok {
		brightness = fmt.Sprintf("at any brightness above %v lux", min)
	}
	return "No upper light limit: the light switches on " + brightness + ".\n" +
		"The follow entry is replaced as a whole, so any earlier limit is removed (set one with --illuminance-max <lux>)."
}
