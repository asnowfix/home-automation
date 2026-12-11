// Package ubus is a small client for the OpenWrt ubus JSON-RPC interface
// (http://<host>/ubus), as served by uhttpd-mod-ubus on access points and
// routers. It holds one session per client, logs in again once when the
// session is refused, and never logs the password or the session id.
//
// Only what the attendance service needs is typed (iwinfo devices and station
// lists); Call reaches any other object and method.
package ubus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// anonymous is the session id ubus grants to callers that have not logged in.
const anonymous = "00000000000000000000000000000000"

// DefaultTimeout bounds every HTTP call when the caller gives no http.Client.
const DefaultTimeout = 5 * time.Second

// ubus status codes (libubus UBUS_STATUS_*), as the first element of a result.
const (
	StatusOK               = 0
	StatusPermissionDenied = 6
)

// jsonrpcAccessDenied is the JSON-RPC error uhttpd returns for an unknown or
// expired session.
const jsonrpcAccessDenied = -32002

var (
	// ErrAccessDenied is returned when a call is refused even after a fresh login.
	ErrAccessDenied = errors.New("ubus: access denied")
	// ErrLoginFailed is returned once a login has been refused. The client does
	// not try again: access points limit failed logins, so a wrong password
	// must not be retried in a loop. Create a new client after fixing it.
	ErrLoginFailed = errors.New("ubus: login refused")
)

// StatusError is a call that reached the object but returned a non-zero ubus status.
type StatusError struct {
	Object, Method string
	Status         int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("ubus: %s.%s: status %d", e.Object, e.Method, e.Status)
}

// Client talks to one ubus endpoint. It is safe for concurrent use.
type Client struct {
	host     string
	username string
	password string
	http     *http.Client

	mu          sync.Mutex
	session     string // "" until logged in
	loginFailed bool
	id          int
}

// New returns a client for http://host/ubus. The credentials are used by
// Login and by the automatic login of Call; an empty password is valid on
// devices that have none set. httpClient may be nil (DefaultTimeout applies).
func New(host, username, password string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultTimeout}
	}
	return &Client{host: host, username: username, password: password, http: httpClient}
}

// Host returns the address the client talks to.
func (c *Client) Host() string { return c.host }

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type response struct {
	Result []json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// errSessionRefused marks a JSON-RPC access-denied answer, so Call can log in again.
var errSessionRefused = errors.New("session refused")

// raw performs one JSON-RPC "call" and returns the data part of the result
// (nil when the method returns no data).
func (c *Client) raw(ctx context.Context, session, object, method string, params any) (json.RawMessage, error) {
	if params == nil {
		params = map[string]any{}
	}
	c.mu.Lock()
	c.id++
	id := c.id
	c.mu.Unlock()
	body, err := json.Marshal(request{JSONRPC: "2.0", ID: id, Method: "call", Params: []any{session, object, method, params}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.host+"/ubus", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// The URL holds no secret; the body (with the session) is not in the error.
		return nil, fmt.Errorf("ubus %s %s.%s: %w", c.host, object, method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ubus %s %s.%s: HTTP %d", c.host, object, method, resp.StatusCode)
	}
	var r response
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("ubus %s %s.%s: %w", c.host, object, method, err)
	}
	if r.Error != nil {
		if r.Error.Code == jsonrpcAccessDenied {
			return nil, errSessionRefused
		}
		return nil, fmt.Errorf("ubus %s %s.%s: JSON-RPC error %d", c.host, object, method, r.Error.Code)
	}
	if len(r.Result) == 0 {
		return nil, fmt.Errorf("ubus %s %s.%s: empty result", c.host, object, method)
	}
	var status int
	if err := json.Unmarshal(r.Result[0], &status); err != nil {
		return nil, fmt.Errorf("ubus %s %s.%s: bad status: %w", c.host, object, method, err)
	}
	if status != StatusOK {
		return nil, &StatusError{Object: object, Method: method, Status: status}
	}
	if len(r.Result) < 2 {
		return nil, nil
	}
	return r.Result[1], nil
}

// Login opens a session with the client's credentials. After one refused
// login it returns ErrLoginFailed without contacting the device again.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	failed := c.loginFailed
	c.mu.Unlock()
	if failed {
		return ErrLoginFailed
	}
	data, err := c.raw(ctx, anonymous, "session", "login", map[string]any{"username": c.username, "password": c.password})
	var se *StatusError
	if errors.As(err, &se) && se.Status == StatusPermissionDenied {
		c.mu.Lock()
		c.loginFailed = true
		c.session = ""
		c.mu.Unlock()
		return ErrLoginFailed
	}
	if err != nil {
		return err
	}
	var s struct {
		Session string `json:"ubus_rpc_session"`
	}
	if err := json.Unmarshal(data, &s); err != nil || s.Session == "" {
		return fmt.Errorf("ubus %s session.login: no session in answer", c.host)
	}
	c.mu.Lock()
	c.session = s.Session
	c.mu.Unlock()
	return nil
}

// Call invokes object.method with params and decodes the answer's data into
// out (which may be nil). It logs in first when there is no session, and logs
// in again once when the session is refused.
func (c *Client) Call(ctx context.Context, object, method string, params, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		session := c.session
		c.mu.Unlock()
		if session == "" {
			if err := c.Login(ctx); err != nil {
				return err
			}
			c.mu.Lock()
			session = c.session
			c.mu.Unlock()
		}
		data, err := c.raw(ctx, session, object, method, params)
		var se *StatusError
		if errors.Is(err, errSessionRefused) || errors.As(err, &se) && se.Status == StatusPermissionDenied {
			c.mu.Lock()
			if c.session == session {
				c.session = ""
			}
			c.mu.Unlock()
			continue
		}
		if err != nil {
			return err
		}
		if out == nil || data == nil {
			return nil
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("ubus %s %s.%s: %w", c.host, object, method, err)
		}
		return nil
	}
	return ErrAccessDenied
}

// Close ends the session, if any. The client can log in again afterwards.
func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	session := c.session
	c.session = ""
	c.mu.Unlock()
	if session == "" {
		return nil
	}
	_, err := c.raw(ctx, session, "session", "destroy", nil)
	return err
}
