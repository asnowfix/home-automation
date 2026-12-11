package attendance

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// SNMPSource lists the Wi-Fi clients of an access point that publishes them
// over SNMP v2c (the house's outdoor access point). The client table is a
// vendor table, so its OIDs come from the configuration, not from the code:
//
//   - clientsOID is the table column whose values are the clients' MAC
//     addresses, walked on every call;
//   - countOID, optional, is a scalar holding the number of clients. When set,
//     a walk that disagrees with it is an error, so a wrong clientsOID (which
//     walks to nothing, without error) reads as a failing access point rather
//     than as an empty house.
//
// The agent gives no signal strength: stations get Signal 0 (unknown).
type SNMPSource struct {
	host       string
	community  string
	clientsOID string
	countOID   string
	timeout    time.Duration
	port       uint16
}

// NewSNMPSource returns a source for the access point at host (port 161).
func NewSNMPSource(host, community, clientsOID, countOID string) *SNMPSource {
	return &SNMPSource{host: host, community: community,
		clientsOID: normalizeOID(clientsOID), countOID: normalizeOID(countOID),
		timeout: 3 * time.Second, port: 161}
}

// Name is the access point's address.
func (s *SNMPSource) Name() string { return s.host }

func normalizeOID(oid string) string {
	oid = strings.TrimSpace(oid)
	if oid != "" && !strings.HasPrefix(oid, ".") {
		oid = "." + oid
	}
	return oid
}

// Stations walks the client table once.
func (s *SNMPSource) Stations(ctx context.Context) ([]Station, error) {
	if s.clientsOID == "" {
		return nil, fmt.Errorf("snmp %s: no client table OID configured", s.host)
	}
	g := &gosnmp.GoSNMP{
		Target:         s.host,
		Port:           s.port,
		Community:      s.community,
		Version:        gosnmp.Version2c,
		Timeout:        s.timeout,
		Retries:        1,
		MaxRepetitions: 20,
		Context:        ctx,
	}
	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("snmp %s: %w", s.host, err)
	}
	defer g.Conn.Close()

	var out []Station
	err := g.BulkWalk(s.clientsOID, func(p gosnmp.SnmpPDU) error {
		mac, err := parseSNMPMAC(p)
		if err != nil {
			return err
		}
		out = append(out, Station{MAC: mac})
		return nil
	})
	if err != nil {
		// gosnmp's errors name the target and the OID, never the community.
		return nil, fmt.Errorf("snmp %s: walk: %w", s.host, err)
	}

	if s.countOID != "" {
		res, err := g.Get([]string{s.countOID})
		if err != nil {
			return nil, fmt.Errorf("snmp %s: count: %w", s.host, err)
		}
		if len(res.Variables) != 1 {
			return nil, fmt.Errorf("snmp %s: count: %d values", s.host, len(res.Variables))
		}
		v := res.Variables[0]
		switch v.Type {
		case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView:
			return nil, fmt.Errorf("snmp %s: count OID not found", s.host)
		}
		if n := gosnmp.ToBigInt(v.Value).Int64(); n != int64(len(out)) {
			return nil, fmt.Errorf("snmp %s: count says %d clients, table lists %d", s.host, n, len(out))
		}
	}
	return out, nil
}

var errUnreadableMAC = errors.New("client with an unreadable address")

// parseSNMPMAC reads a client address as the agent sends it: either 6 raw
// bytes (the MacAddress textual convention) or text such as
// "AA-BB-CC-DD-EE-FF" or "aa:bb:cc:dd:ee:ff", possibly NUL-terminated. The
// error never includes the value, which may be a phone's address.
func parseSNMPMAC(p gosnmp.SnmpPDU) (net.HardwareAddr, error) {
	b, ok := p.Value.([]byte)
	if !ok {
		return nil, errUnreadableMAC
	}
	if len(b) == 6 {
		return net.HardwareAddr(append([]byte(nil), b...)), nil
	}
	text := strings.TrimRight(string(b), "\x00 ")
	mac, err := net.ParseMAC(text) // accepts ":" and "-" separators
	if err != nil || len(mac) != 6 {
		return nil, errUnreadableMAC
	}
	return mac, nil
}
