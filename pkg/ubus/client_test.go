package ubus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAP is an in-memory ubus endpoint: one password, sessions it can expire,
// and a station list per interface.
type fakeAP struct {
	mu       sync.Mutex
	password string
	sessions map[string]bool
	next     int
	logins   int
	stations map[string][]map[string]any
	calls    []string // object.method of every call
	lastBody string
}

func newFakeAP(password string) *fakeAP {
	return &fakeAP{password: password, sessions: map[string]bool{}, stations: map[string][]map[string]any{
		"ath0": {{"mac": "AA:BB:CC:DD:EE:01", "signal": -50, "noise": -95, "inactive": 0, "rx": map[string]any{"rate": 1}}},
		"ath1": {},
	}}
}

func (f *fakeAP) expireAll() {
	f.mu.Lock()
	f.sessions = map[string]bool{}
	f.mu.Unlock()
}

func (f *fakeAP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Params []json.RawMessage `json:"params"`
	}
	raw := new(strings.Builder)
	if err := json.NewDecoder(teeReader{r, raw}).Decode(&req); err != nil || len(req.Params) != 4 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var session, object, method string
	_ = json.Unmarshal(req.Params[0], &session)
	_ = json.Unmarshal(req.Params[1], &object)
	_ = json.Unmarshal(req.Params[2], &method)
	var params map[string]any
	_ = json.Unmarshal(req.Params[3], &params)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, object+"."+method)
	f.lastBody = raw.String()
	reply := func(result ...any) { _ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result}) }

	if object == "session" && method == "login" {
		f.logins++
		if params["password"] != f.password {
			reply(StatusPermissionDenied, map[string]any{"attempts_left": 2})
			return
		}
		f.next++
		s := strings.Repeat("ab", 15) + string(rune('0'+f.next%10)) + "x"
		f.sessions[s] = true
		reply(StatusOK, map[string]any{"ubus_rpc_session": s, "timeout": 300})
		return
	}
	if !f.sessions[session] {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32002, "message": "Access denied"}})
		return
	}
	switch object + "." + method {
	case "session.destroy":
		delete(f.sessions, session)
		reply(StatusOK)
	case "iwinfo.devices":
		reply(StatusOK, map[string]any{"devices": []string{"wifi1", "wifi0", "ath0", "ath1"}})
	case "iwinfo.assoclist":
		st, ok := f.stations[params["device"].(string)]
		if !ok {
			reply(2) // UBUS_STATUS_INVALID_ARGUMENT
			return
		}
		reply(StatusOK, map[string]any{"results": st})
	default:
		reply(3) // UBUS_STATUS_METHOD_NOT_FOUND
	}
}

type teeReader struct {
	r *http.Request
	w *strings.Builder
}

func (t teeReader) Read(p []byte) (int, error) {
	n, err := t.r.Body.Read(p)
	t.w.Write(p[:n])
	return n, err
}

func start(t *testing.T, ap http.Handler) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(ap)
	t.Cleanup(srv.Close)
	return srv, strings.TrimPrefix(srv.URL, "http://")
}

func TestAssocList_LogsInOnceAndReusesSession(t *testing.T) {
	ap := newFakeAP("")
	_, host := start(t, ap)
	c := New(host, "root", "", nil)
	ctx := context.Background()

	devs, err := c.Devices(ctx)
	if err != nil {
		t.Fatalf("Devices: %v", err)
	}
	if len(devs) != 4 {
		t.Fatalf("Devices = %v", devs)
	}
	st, err := c.AssocList(ctx, "ath0")
	if err != nil {
		t.Fatalf("AssocList: %v", err)
	}
	if len(st) != 1 || st[0].MAC != "AA:BB:CC:DD:EE:01" || st[0].Signal != -50 {
		t.Fatalf("AssocList = %+v", st)
	}
	empty, err := c.AssocList(ctx, "ath1")
	if err != nil || len(empty) != 0 {
		t.Fatalf("AssocList(ath1) = %v, %v; want empty, nil", empty, err)
	}
	if ap.logins != 1 {
		t.Errorf("logins = %d, want 1", ap.logins)
	}
}

func TestCall_LogsInAgainWhenSessionExpires(t *testing.T) {
	ap := newFakeAP("")
	_, host := start(t, ap)
	c := New(host, "root", "", nil)
	ctx := context.Background()
	if _, err := c.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	ap.expireAll()
	if _, err := c.AssocList(ctx, "ath0"); err != nil {
		t.Fatalf("AssocList after expiry: %v", err)
	}
	if ap.logins != 2 {
		t.Errorf("logins = %d, want 2", ap.logins)
	}
}

func TestLogin_RefusedOnceThenNeverRetried(t *testing.T) {
	ap := newFakeAP("right")
	_, host := start(t, ap)
	c := New(host, "root", "wrong", nil)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.Devices(ctx); !errors.Is(err, ErrLoginFailed) {
			t.Fatalf("call %d: err = %v, want ErrLoginFailed", i, err)
		}
	}
	if ap.logins != 1 {
		t.Errorf("logins = %d, want 1 (a refused login must not be retried)", ap.logins)
	}
}

func TestCall_StatusErrorIsReturned(t *testing.T) {
	ap := newFakeAP("")
	_, host := start(t, ap)
	c := New(host, "root", "", nil)
	_, err := c.AssocList(context.Background(), "nope")
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 2 {
		t.Fatalf("err = %v, want StatusError 2", err)
	}
}

func TestErrors_NeverContainPasswordOrSession(t *testing.T) {
	const secret = "s3cr3t-pass"
	ap := newFakeAP(secret)
	srv, host := start(t, ap)
	c := New(host, "root", secret, nil)
	ctx := context.Background()
	if _, err := c.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()

	// A transport error and a status error: neither may carry a secret.
	_, statusErr := c.AssocList(ctx, "nope")
	srv.Close()
	_, netErr := c.AssocList(ctx, "ath0")
	for _, err := range []error{statusErr, netErr} {
		if err == nil {
			t.Fatal("expected an error")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), session) {
			t.Errorf("error leaks a secret: %v", err)
		}
	}
}

func TestCall_Timeout(t *testing.T) {
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	_, host := start(t, slow)
	c := New(host, "root", "", &http.Client{Timeout: 100 * time.Millisecond})
	t0 := time.Now()
	if _, err := c.Devices(context.Background()); err == nil {
		t.Fatal("expected a timeout error")
	}
	if d := time.Since(t0); d > time.Second {
		t.Errorf("call took %v, want about 100ms", d)
	}
}

func TestClose_DestroysSession(t *testing.T) {
	ap := newFakeAP("")
	_, host := start(t, ap)
	c := New(host, "root", "", nil)
	ctx := context.Background()
	if _, err := c.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(ap.sessions) != 0 {
		t.Errorf("sessions left: %d", len(ap.sessions))
	}
	if err := c.Close(ctx); err != nil {
		t.Errorf("second Close: %v", err)
	}
}
