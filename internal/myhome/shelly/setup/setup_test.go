package setup

import (
	"testing"

	"github.com/asnowfix/home-automation/pkg/shelly/types"
)

// A brand-new device has an address but is not on the broker yet, while our own broker client is
// connected: HTTP must win (#963).
func TestPickChannel(t *testing.T) {
	cases := []struct {
		name          string
		http, mqtt    bool
		want          types.Channel
		wantAvailable bool
	}{
		{"new device: address and broker client", true, true, types.ChannelHttp, true},
		{"address only", true, false, types.ChannelHttp, true},
		{"known by id only", false, true, types.ChannelMqtt, true},
		{"nothing", false, false, types.ChannelDefault, false},
	}
	for _, c := range cases {
		got, ok := pickChannel(c.http, c.mqtt)
		if got != c.want || ok != c.wantAvailable {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", c.name, got, ok, c.want, c.wantAvailable)
		}
	}
}
