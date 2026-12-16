package attendance

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/asnowfix/home-automation/pkg/ubus"
)

// UbusSource lists the stations of an access point that speaks OpenWrt ubus
// JSON-RPC (the house's indoor access points). It lists the Wi-Fi interfaces
// once and reads each one's station list on every call.
type UbusSource struct {
	client *ubus.Client

	mu     sync.Mutex
	ifaces []string // cached iwinfo devices; nil until listed
}

// NewUbusSource returns a source for the access point at host.
func NewUbusSource(host, username, password string) *UbusSource {
	return &UbusSource{client: ubus.New(host, username, password, nil)}
}

// Name is the access point's address.
func (s *UbusSource) Name() string { return s.client.Host() }

// Stations returns every station associated to any of the access point's
// Wi-Fi interfaces.
func (s *UbusSource) Stations(ctx context.Context) ([]Station, error) {
	s.mu.Lock()
	ifaces := s.ifaces
	s.mu.Unlock()
	if ifaces == nil {
		var err error
		if ifaces, err = s.client.Devices(ctx); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.ifaces = ifaces
		s.mu.Unlock()
	}
	var out []Station
	for _, iface := range ifaces {
		list, err := s.client.AssocList(ctx, iface)
		var se *ubus.StatusError
		if errors.As(err, &se) {
			// The interface list changed (a radio restarted): list it again next time.
			s.mu.Lock()
			s.ifaces = nil
			s.mu.Unlock()
			return nil, err
		}
		if err != nil {
			return nil, err
		}
		for _, st := range list {
			mac, err := net.ParseMAC(st.MAC)
			if err != nil {
				return nil, fmt.Errorf("ubus %s: station with an unreadable address", s.Name())
			}
			out = append(out, Station{MAC: mac, Signal: st.Signal})
		}
	}
	return out, nil
}
