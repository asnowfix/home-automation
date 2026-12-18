package attendance

import (
	"context"
	"net"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/gosnmp/gosnmp"
)

// Test OIDs: a made-up enterprise number, as the real one stays out of the
// repository (it would name the access point's make).
const (
	testClients = ".1.3.6.1.4.1.99999.1.2.1.2"
	testCount   = ".1.3.6.1.4.1.99999.1.1.0"
)

// fakeAgent is a minimal SNMP v2c agent over UDP that answers Get, GetNext
// and GetBulk from a fixed table, and stays silent on a wrong community, as
// real agents do.
type fakeAgent struct {
	community string
	oids      []string // sorted
	values    map[string]gosnmp.SnmpPDU
}

func newFakeAgent(t *testing.T, community string, pdus []gosnmp.SnmpPDU) (host string, port uint16) {
	t.Helper()
	a := &fakeAgent{community: community, values: map[string]gosnmp.SnmpPDU{}}
	for _, p := range pdus {
		a.oids = append(a.oids, p.Name)
		a.values[p.Name] = p
	}
	sort.Slice(a.oids, func(i, j int) bool { return oidLess(a.oids[i], a.oids[j]) })
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	go a.serve(conn)
	addr := conn.LocalAddr().(*net.UDPAddr)
	return "127.0.0.1", uint16(addr.Port)
}

func oidLess(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "."), "."), strings.Split(strings.TrimPrefix(b, "."), ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] == pb[i] {
			continue
		}
		if len(pa[i]) != len(pb[i]) {
			return len(pa[i]) < len(pb[i])
		}
		return pa[i] < pb[i]
	}
	return len(pa) < len(pb)
}

// next returns the first OID strictly after oid, or "".
func (a *fakeAgent) next(oid string) string {
	for _, o := range a.oids {
		if oidLess(oid, o) {
			return o
		}
	}
	return ""
}

func (a *fakeAgent) serve(conn net.PacketConn) {
	dec := &gosnmp.GoSNMP{Version: gosnmp.Version2c, Logger: gosnmp.NewLogger(nil)}
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		req, err := dec.SnmpDecodePacket(buf[:n])
		if err != nil || req.Community != a.community {
			continue
		}
		var vars []gosnmp.SnmpPDU
		end := func(name string) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Name: name, Type: gosnmp.EndOfMibView} }
		switch req.PDUType {
		case gosnmp.GetRequest:
			for _, v := range req.Variables {
				if p, ok := a.values[v.Name]; ok {
					vars = append(vars, p)
				} else {
					vars = append(vars, gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.NoSuchObject})
				}
			}
		case gosnmp.GetNextRequest:
			for _, v := range req.Variables {
				if o := a.next(v.Name); o != "" {
					vars = append(vars, a.values[o])
				} else {
					vars = append(vars, end(v.Name))
				}
			}
		case gosnmp.GetBulkRequest:
			o := req.Variables[0].Name
			for i := 0; i < int(req.MaxRepetitions); i++ {
				nx := a.next(o)
				if nx == "" {
					vars = append(vars, end(o))
					break
				}
				vars = append(vars, a.values[nx])
				o = nx
			}
		default:
			continue
		}
		resp := &gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: req.Community,
			PDUType: gosnmp.GetResponse, RequestID: req.RequestID, Variables: vars,
			Logger: gosnmp.NewLogger(nil)}
		out, err := resp.MarshalMsg()
		if err != nil {
			continue
		}
		_, _ = conn.WriteTo(out, from)
	}
}

func octets(name, v string) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: name, Type: gosnmp.OctetString, Value: []byte(v)}
}

func integer(name string, v int) gosnmp.SnmpPDU {
	return gosnmp.SnmpPDU{Name: name, Type: gosnmp.Integer, Value: v}
}

// table is what the access point answers: a count, an index column, the MAC
// column (NUL-terminated text, as measured), and an unrelated OID after it.
func table(count int, macs ...string) []gosnmp.SnmpPDU {
	pdus := []gosnmp.SnmpPDU{
		integer(".1.3.6.1.2.1.1.3.0", 1234),
		integer(testCount, count),
		integer(".1.3.6.1.4.1.99999.2.1.0", 0),
	}
	for i, m := range macs {
		idx := "." + string(rune('1'+i))
		pdus = append(pdus, integer(".1.3.6.1.4.1.99999.1.2.1.1"+idx, i+1), octets(testClients+idx, m+"\x00"))
	}
	return pdus
}

func source(host string, port uint16, community, count string) *SNMPSource {
	s := NewSNMPSource(host, community, strings.TrimPrefix(testClients, "."), count)
	s.port, s.timeout = port, 300*time.Millisecond
	return s
}

func TestSNMPSource_ListsClients(t *testing.T) {
	host, port := newFakeAgent(t, "get-test", table(3, "54-32-04-00-00-01", "DA-00-00-00-00-01", "28-37-2F-00-00-02"))
	got, err := source(host, port, "get-test", testCount).Stations(context.Background())
	if err != nil {
		t.Fatalf("Stations: %v", err)
	}
	var macs []string
	for _, s := range got {
		macs = append(macs, s.MAC.String())
		if s.Signal != 0 {
			t.Errorf("signal %d, want 0 (unknown)", s.Signal)
		}
	}
	want := "54:32:04:00:00:01 da:00:00:00:00:01 28:37:2f:00:00:02"
	if strings.Join(macs, " ") != want {
		t.Fatalf("MACs = %v, want %s", macs, want)
	}
}

func TestSNMPSource_RawMACBytes(t *testing.T) {
	pdus := []gosnmp.SnmpPDU{{Name: testClients + ".1", Type: gosnmp.OctetString, Value: []byte{0xda, 0, 0, 0, 0, 1}}}
	host, port := newFakeAgent(t, "c", pdus)
	got, err := source(host, port, "c", "").Stations(context.Background())
	if err != nil || len(got) != 1 || !private(got[0].MAC) {
		t.Fatalf("Stations = %v, %v", got, err)
	}
}

func TestSNMPSource_EmptyTable(t *testing.T) {
	host, port := newFakeAgent(t, "c", table(0))
	got, err := source(host, port, "c", testCount).Stations(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("Stations = %v, %v; want none, no error", got, err)
	}
}

func TestSNMPSource_WrongOIDIsAnErrorWithCount(t *testing.T) {
	// A mistyped client OID walks to nothing; the count catches it, so a
	// configuration error reads as a failing access point, not an empty house.
	host, port := newFakeAgent(t, "c", table(2, "54-32-04-00-00-01", "DA-00-00-00-00-01"))
	s := source(host, port, "c", testCount)
	s.clientsOID = ".1.3.6.1.4.1.99999.7"
	if _, err := s.Stations(context.Background()); err == nil || !strings.Contains(err.Error(), "count says 2") {
		t.Fatalf("err = %v, want a count mismatch", err)
	}
}

func TestSNMPSource_MissingCountOID(t *testing.T) {
	host, port := newFakeAgent(t, "c", table(1, "54-32-04-00-00-01"))
	if _, err := source(host, port, "c", ".1.3.6.1.4.1.99999.9.0").Stations(context.Background()); err == nil {
		t.Fatal("want an error for a count OID the agent does not have")
	}
}

func TestSNMPSource_WrongCommunityTimesOutWithoutLeakingIt(t *testing.T) {
	host, port := newFakeAgent(t, "right", table(1, "54-32-04-00-00-01"))
	_, err := source(host, port, "wrong-secret", testCount).Stations(context.Background())
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "wrong-secret") {
		t.Errorf("the community leaked into the error: %v", err)
	}
}

func TestSNMPSource_UnreadableAddressHidesValue(t *testing.T) {
	host, port := newFakeAgent(t, "c", []gosnmp.SnmpPDU{octets(testClients+".1", "DA-00-not-a-mac\x00")})
	_, err := source(host, port, "c", "").Stations(context.Background())
	if err == nil || strings.Contains(err.Error(), "DA-00") {
		t.Fatalf("err = %v, want an error without the value", err)
	}
}

func TestSNMPSource_NoOIDConfigured(t *testing.T) {
	if _, err := NewSNMPSource("192.168.1.4", "c", "", "").Stations(context.Background()); err == nil {
		t.Fatal("want an error")
	}
}

func TestPoll_UnknownSignalLosesToMeasured(t *testing.T) {
	// The same phone on an SNMP source (no signal) and a ubus source (-70):
	// it counts once, on the access point that measured it.
	a := &fakeSource{name: "snmp", list: []Station{st(phoneMAC, 0)}}
	b := &fakeSource{name: "ubus", list: []Station{st(phoneMAC, -70)}}
	for _, order := range [][]StationSource{{a, b}, {b, a}} {
		c := NewWifiCollector(logr.Discard(), order, nil, nil)
		e := find(c.Poll(context.Background(), time.Unix(0, 0)), StationsChangedEvent)
		byAP := e.Data["aps"].(map[string]Counts)
		if e.Data["total"] != 1 || byAP["ubus"].Private != 1 || byAP["snmp"].Total != 0 {
			t.Fatalf("order %s first: %+v", order[0].Name(), e.Data)
		}
	}
}
