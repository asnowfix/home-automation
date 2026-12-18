package ui

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"github.com/asnowfix/home-automation/internal/myhome"
	sswitchsvc "github.com/asnowfix/home-automation/internal/myhome/shelly/sswitch"
	"github.com/asnowfix/home-automation/internal/myhome/ui/static"
	"github.com/asnowfix/home-automation/pkg/shelly"
	pkgshelly "github.com/asnowfix/home-automation/pkg/shelly/shelly"
	"github.com/asnowfix/home-automation/pkg/shelly/sswitch"
	"io"
	"strings"
	"sync"
	"text/template"

	"github.com/asnowfix/home-automation/internal/global"

	"github.com/go-logr/logr"
)

// staticFS holds only the index page template; every other static asset is
// embedded by the static package and served from static.Assets.
//
//go:embed static/index.html
var staticFS embed.FS

// DeviceRegistry is the device-lookup capability the UI layer needs to render
// dashboards. It's defined here (rather than importing devices.DeviceRegistry)
// so any live device source can be passed in without requiring unrelated
// methods (Load, Flush, SetDeviceRoom, ...) that a live device manager may
// not forward. Pass the in-memory device manager/cache here, not raw
// storage — only a live source has each device's Impl()/Status attached,
// which DeviceToView needs to show real switch Output state.
type DeviceRegistry interface {
	GetAllDevices(ctx context.Context) ([]*myhome.Device, error)
	GetDeviceById(ctx context.Context, id string) (*myhome.Device, error)
	GetDeviceByAny(ctx context.Context, identifier string) (*myhome.Device, error)
}

// DeviceView represents a device for rendering in the UI
type DeviceView struct {
	Name                 string                          `json:"name"`
	Id                   string                          `json:"id"`
	Manufacturer         string                          `json:"manufacturer"`
	Host                 string                          `json:"host"`
	LinkToken            string                          `json:"link_token"`
	HasWebUI             bool                            `json:"has_web_ui"` // true if the device exposes an HTTP web UI at all (excludes BLU); reachability itself is resolved live when the link is opened, see internal/myhome/proxy
	IsRefreshable        bool                            `json:"is_refreshable"`
	HasHeaterScript      bool                            `json:"has_heater_script"`
	HasDoorSensor        bool                            `json:"has_door_sensor"`               // true if device has door/window sensing capability
	HasTemperatureSensor bool                            `json:"has_temperature_sensor"`        // true if device has temperature sensing capability
	HasHumiditySensor    bool                            `json:"has_humidity_sensor"`           // true if device has humidity sensing capability
	DeviceTypeEmoji      string                          `json:"device_type_emoji"`             // Emoji indicating device type (e.g., 🌡️ for thermometer, 🚶 for motion)
	Temperature          *float64                        `json:"temperature,omitempty"`         // Current temperature in Celsius (nil if not a thermometer)
	Humidity             *float64                        `json:"humidity,omitempty"`            // Current humidity in percentage (nil if not a humidity sensor)
	DoorOpened           *bool                           `json:"door_opened,omitempty"`         // true if door/window is open, false if closed (nil if not a door/window sensor)
	Switches             map[int]pkgshelly.SwitchSummary `json:"switches,omitempty"`            // Switches on the device (nil if not a switch)
	IsPoolPump           bool                            `json:"is_pool_pump,omitempty"`        // true if this is the configured pool pump device
	TurnoverAchieved     *float64                        `json:"turnover_achieved,omitempty"`   // pool volumes filtered in the last 24 h (nil = unknown or not IsPoolPump)
	TurnoverTarget       *float64                        `json:"turnover_target,omitempty"`     // configured daily turnover target, times/day (nil unless IsPoolPump)
	WaterSupplyActive    *bool                           `json:"water_supply_active,omitempty"` // true = water-supply protection engaged, pump paused (nil unless IsPoolPump)
	Starting             bool                            `json:"-"`                             // daemon still in its post-start phase (#763): unknown switches render "Starting…", not a bare unknown
	SwitchUnknown        map[int]bool                    `json:"-"`                             // switch ids whose state the daemon has not seen yet: the row shows a disabled button, not "off"
}

// applyPoolStatus enriches views in place with the configured pool device's
// turnover and water-supply status from the pool.snapshot RPC method
// (myhome/daemon/pool_rpc.go), once rather than once per device. pool.snapshot
// answers from daemon memory only, so rendering never reaches the pool device
// (#731, AGENTS.md Rule 3). A field the daemon does not know yet stays nil and
// renders as "--".
func applyPoolStatus(ctx context.Context, views []DeviceView) {
	mh, err := myhome.Methods(myhome.PoolSnapshot)
	if err != nil {
		return // pool RPC not registered (pool tracking disabled)
	}
	res, err := mh.ActionE(ctx, nil)
	if err != nil {
		return
	}
	snap, ok := res.(*myhome.PoolSnapshotResult)
	if !ok {
		return
	}
	for i := range views {
		if views[i].Id != snap.DeviceID {
			continue
		}
		views[i].IsPoolPump = true
		views[i].TurnoverAchieved = snap.Turnover24h // rolling 24 h, not the device-day counter
		views[i].TurnoverTarget = snap.TurnoverTarget
		views[i].WaterSupplyActive = snap.WaterSupplyActive
	}
}

// IndexData holds the data for rendering the index page
type IndexData struct {
	Version string
}

// index template and renderer
var indexTmpl *template.Template

// assetHashes caches the content-hash suffix of each embedded asset.
var assetHashes sync.Map

// assetURL returns an embedded asset's path with a "?v=<hash>" query derived
// from its bytes. Assets are served immutable for a year, so the URL must change
// whenever the content does; the build version cannot do that (every hand build
// reports the same one). Unknown paths are returned unchanged.
func assetURL(path string) string {
	if v, ok := assetHashes.Load(path); ok {
		return path + "?v=" + v.(string)
	}
	a, ok := static.Assets[path]
	if !ok {
		return path
	}
	h := contentHash(a.Content)
	assetHashes.Store(path, h)
	return path + "?v=" + h
}

// contentHash is the first 12 hex digits of the SHA-256 of b.
func contentHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

func init() {
	indexContent, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		panic(err)
	}

	// Create template with custom functions
	tmpl := template.New("index").Funcs(template.FuncMap{
		"lower": strings.ToLower,
		"asset": assetURL,
	})
	indexTmpl = template.Must(tmpl.Parse(string(indexContent)))
}

// DeviceToView converts a myhome.Device to ui.DeviceView for SSE broadcasting and UI rendering
// This is the canonical conversion function used by both initial page rendering and SSE updates
func DeviceToView(ctx context.Context, d *myhome.Device) DeviceView {
	log, err := logr.FromContext(ctx)
	if err != nil {
		panic("BUG: No logger initialized")
	}

	name := d.Name()
	if name == "" {
		name = d.Id()
	}
	host := d.Host()
	token := host
	if token == "" {
		token = d.Name()
		if token == "" {
			token = d.Id()
		}
	}

	// Check for heater script
	hasHeater := hasHeaterScript(d)

	// Check for temperature capability
	hasTemp := strings.HasPrefix(d.Id(), "shellyht-")
	if !hasTemp && d.Info != nil && d.Info.BTHome != nil {
		for _, cap := range d.Info.BTHome.Capabilities {
			if cap == "temperature" {
				hasTemp = true
				break
			}
		}
	}

	hasHumidity := strings.HasPrefix(d.Id(), "shellyht-")
	if !hasHumidity && d.Info != nil && d.Info.BTHome != nil {
		for _, cap := range d.Info.BTHome.Capabilities {
			if cap == "humidity" {
				hasHumidity = true
				break
			}
		}
	}

	// Check for window/door capability
	hasDoor := false
	if d.Info != nil && d.Info.BTHome != nil {
		for _, cap := range d.Info.BTHome.Capabilities {
			if cap == "window" {
				hasDoor = true
				break
			}
		}
	}

	// Get device type emoji
	emoji := ""
	if strings.HasPrefix(d.Id(), "shellyht-") {
		emoji = "🌡️"
	} else if d.Info != nil && d.Info.BTHome != nil {
		caps := d.Info.BTHome.Capabilities
		hasMotion := false
		hasButton := false
		for _, cap := range caps {
			switch cap {
			case "motion":
				hasMotion = true
			case "button":
				hasButton = true
			}
		}
		// Priority: motion > window > button > temperature
		if hasMotion {
			emoji = "🚶"
		} else if hasDoor {
			emoji = "🚪"
		} else if hasButton {
			emoji = "🔘"
		} else if hasTemp {
			emoji = "🌡️"
		}
	}

	// Check if device is refreshable
	isRefreshable := !shelly.IsBluDevice(d.Id()) && !shelly.IsGen1Device(d.Id())

	// BLU devices are BLE-only sensors with no HTTP/web interface at all.
	// Everything else has one, whether or not we currently have a cached
	// dialable address for it — Host is no longer persisted (see #252), and
	// the /devices/{token}/ proxy route resolves the device live (via MAC,
	// then mDNS on its device ID) at click time instead.
	hasWebUI := !shelly.IsBluDevice(d.Id())

	// Get switch information
	switches := make(map[int]pkgshelly.SwitchSummary)
	unknown := make(map[int]bool)

	// First try to get switches from config if available
	if d.Config != nil {
		log.V(1).Info("Device has config", "device", d.Id(), "switch0", d.Config.Switch0 != nil, "switch1", d.Config.Switch1 != nil)

		// Get device implementation to access status
		var status *pkgshelly.Status
		var sd *shelly.Device
		if impl, ok := d.Impl().(*shelly.Device); ok && impl != nil {
			sd = impl
			status = sd.Status()
		}

		for _, sw := range []*sswitch.Config{d.Config.Switch0, d.Config.Switch1, d.Config.Switch2, d.Config.Switch3} {
			if sw != nil {
				output := false
				// A switch with no status yet is unknown, not off.
				known := false
				// Get actual switch status if available
				if status != nil {
					switch sw.Id {
					case 0:
						if status.Switch0 != nil {
							output = status.Switch0.Output
							known = true
						}
					case 1:
						if status.Switch1 != nil {
							output = status.Switch1.Output
							known = true
						}
					case 2:
						if status.Switch2 != nil {
							output = status.Switch2.Output
							known = true
						}
					case 3:
						if status.Switch3 != nil {
							output = status.Switch3.Output
							known = true
						}
					}
				}

				// Active/on color depends on the normally-closed KVS key when present:
				// the raw Output only means "on" if it matches the device's configured on-value.
				// Rendering never calls the device (#732): the polarity comes from the
				// cache the refresh path fills, and an unresolved one shows as unknown.
				isOn := output
				if sd != nil {
					if onValue, resolved := sswitchsvc.OnValueCached(d.Id(), sw.Id); resolved {
						isOn = output == onValue
					} else {
						known = false
					}
				}

				switches[sw.Id] = pkgshelly.SwitchSummary{
					Id:   sw.Id,
					Name: sw.Name,
					On:   isOn,
				}
				if !known {
					unknown[sw.Id] = true
				}
			}
		}
		log.V(1).Info("Loaded switches from config", "device", d.Id(), "count", len(switches))
	}
	// A device without config shows no switches: it is never queried while rendering (#732).

	// Extract sensor values from cached device status
	var temperature *float64
	var humidity *float64
	var doorOpened *bool

	if d.Status != nil && d.Status.Sensors != nil {
		temperature = d.Status.Sensors.Temperature
		humidity = d.Status.Sensors.Humidity

		// Convert Window sensor (0=closed, 1=open) to DoorOpened bool
		if d.Status.Sensors.Window != nil {
			opened := *d.Status.Sensors.Window == 1
			doorOpened = &opened
		}

		// Debug logging to trace sensor values
		log.V(1).Info("DeviceToView sensor values",
			"device_id", d.Id(),
			"temperature", temperature,
			"humidity", humidity,
			"window", d.Status.Sensors.Window,
			"door_opened", doorOpened)
	} else {
		log.V(1).Info("DeviceToView no sensor data",
			"device_id", d.Id(),
			"has_status", d.Status != nil,
			"has_sensors", d.Status != nil && d.Status.Sensors != nil)
	}

	return DeviceView{
		Id:                   d.Id(),
		Name:                 name,
		Manufacturer:         d.Manufacturer(),
		Host:                 host,
		LinkToken:            token,
		HasWebUI:             hasWebUI,
		IsRefreshable:        isRefreshable,
		HasHeaterScript:      hasHeater,
		HasDoorSensor:        hasDoor,
		HasTemperatureSensor: hasTemp,
		HasHumiditySensor:    hasHumidity,
		DeviceTypeEmoji:      emoji,
		Temperature:          temperature,
		Humidity:             humidity,
		DoorOpened:           doorOpened,
		Switches:             switches,
		SwitchUnknown:        unknown,
		Starting:             IsStarting() && len(unknown) > 0,
	}
}

// RenderIndex renders the index page.
// Device cards are loaded separately by the client via hx-get="/htmx/devices"
// (see HTMXHandler.DeviceCards), so this does not enumerate devices itself —
// that work would be discarded and was the dominant cost of loading this
// page (see #390).
func RenderIndex(ctx context.Context, w io.Writer) error {
	data := IndexData{
		Version: ctx.Value(global.VersionKey).(string),
	}
	return indexTmpl.Execute(w, data)
}

// hasHeaterScript reports whether the device's config lists a script named heater.js.
func hasHeaterScript(d *myhome.Device) bool {
	if d.Config == nil {
		return false
	}
	for _, s := range []*pkgshelly.ScriptInfo{d.Config.Script1, d.Config.Script2, d.Config.Script3, d.Config.Script4} {
		if s != nil && s.Name == "heater.js" {
			return true
		}
	}
	return false
}
