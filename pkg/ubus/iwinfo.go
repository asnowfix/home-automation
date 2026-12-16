package ubus

import "context"

// Station is one Wi-Fi station associated to an interface (iwinfo.assoclist).
// Only the fields the attendance service uses are decoded.
type Station struct {
	MAC      string `json:"mac"`      // as reported, e.g. "AA:BB:CC:DD:EE:FF"
	Signal   int    `json:"signal"`   // dBm
	Noise    int    `json:"noise"`    // dBm
	Inactive int    `json:"inactive"` // ms since last activity; some drivers always report 0
}

// Devices lists the Wi-Fi interfaces known to iwinfo (radios and virtual
// interfaces alike; a radio simply has no station).
func (c *Client) Devices(ctx context.Context) ([]string, error) {
	var out struct {
		Devices []string `json:"devices"`
	}
	if err := c.Call(ctx, "iwinfo", "devices", nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// AssocList lists the stations associated to one Wi-Fi interface.
func (c *Client) AssocList(ctx context.Context, device string) ([]Station, error) {
	var out struct {
		Results []Station `json:"results"`
	}
	if err := c.Call(ctx, "iwinfo", "assoclist", map[string]any{"device": device}, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}
