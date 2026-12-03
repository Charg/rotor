// Package hc is a client for herdr-core, the process that owns herdr's terminals.
//
// The wire format is JSON-RPC 2.0 over a unix socket, one JSON object per line. Each call opens its
// own connection, sends one request and reads one response. events.subscribe is the exception: its
// connection stays open and carries notifications (see Stream). The authoritative API is the core's
// own OpenRPC document (`hc schema`).
package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Generation is the core protocol generation this client speaks.
const Generation = 1

// RequiredMethods are the core methods rotor calls. CheckCompat fails if the core lacks any.
var RequiredMethods = []string{
	"server.status", "terminal.run", "terminal.get", "terminal.list", "terminal.send",
	"terminal.keys", "terminal.interrupt", "terminal.read", "terminal.wait", "terminal.label",
	"terminal.kill", "terminal.rm", "events.subscribe",
}

// API is the part of herdr-core rotor uses. *Client implements it against a live core and
// hctest.Fake implements it in memory. A target is an address (t7) or a name.
type API interface {
	ServerStatus(ctx context.Context) (ServerStatus, error)

	// Run starts a program in a new terminal (always with no_parent).
	Run(ctx context.Context, p RunParams) (Terminal, error)
	// Get returns one terminal, live or finished.
	Get(ctx context.Context, target string) (Terminal, error)
	// List returns terminals matching p.
	List(ctx context.Context, p ListParams) ([]Terminal, error)
	// Label sets labels; an empty value removes that label.
	Label(ctx context.Context, target string, labels map[string]string) (Terminal, error)

	// Send pastes text and presses Enter. A blocked program refuses with KindBlocked.
	Send(ctx context.Context, p SendParams) (SendResult, error)
	// Keys presses named keys: enter, esc, tab, up, down, ctrl+c, ...
	Keys(ctx context.Context, target string, keys ...string) (KeysResult, error)
	// Interrupt presses the stop key (esc for agents, else ctrl+c) and reports the effect.
	Interrupt(ctx context.Context, target string) (InterruptResult, error)
	// Read returns the screen plus lines of history.
	Read(ctx context.Context, target string, lines int) (ReadResult, error)
	// Wait blocks until the program is not working, exits, or prints p.Output.
	Wait(ctx context.Context, p WaitParams) (WaitResult, error)

	// Kill ends the program (hangup, terminate, kill) and returns the finished terminal.
	Kill(ctx context.Context, target string) (Terminal, error)
	// Remove forgets a finished terminal. A live one fails with KindLive.
	Remove(ctx context.Context, target string) error

	// Subscribe streams a snapshot and then changes for matching terminals until ctx is done,
	// reconnecting as needed. See Stream.
	Subscribe(ctx context.Context, p SubscribeParams) Stream
}

// ListByLabels returns the live terminals carrying every label in labels, or all of them, finished
// too, when all is set.
func ListByLabels(ctx context.Context, api API, labels map[string]string, all bool) ([]Terminal, error) {
	return api.List(ctx, ListParams{All: all, Labels: labels})
}

// Error kinds the core returns (error.data.kind). Branch on these with IsKind.
const (
	KindNotFound              = "not_found"
	KindFinished              = "finished"
	KindBlocked               = "blocked"
	KindStatusMismatch        = "status_mismatch"
	KindNameTaken             = "name_taken"
	KindLive                  = "live"
	KindSpawnFailed           = "spawn_failed"
	KindUnavailable           = "unavailable"
	KindInvalidParams         = "invalid_params"
	KindInvalidTemplate       = "invalid_template"
	KindMachineUnknown        = "machine_unknown"
	KindNeedsTarget           = "needs_target"
	KindConfig                = "config"
	KindConflict              = "conflict"
	KindUnknownMethod         = "unknown_method"
	KindUnsupportedGeneration = "unsupported_generation"
)

// Error is a JSON-RPC error returned by the core.
type Error struct {
	Method  string
	Code    int
	Message string
	Kind    string
	Hint    string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("hc %s: %s: %s", e.Method, e.Kind, e.Message)
	if e.Hint != "" {
		s += " (" + e.Hint + ")"
	}
	return s
}

// IsKind reports whether err is a core error of the given kind.
func IsKind(err error, kind string) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == kind
}

// CompatError means the core can't serve this version of rotor.
type CompatError struct {
	Version string
	// Generation is set when the core refused rotor's protocol generation.
	Generation bool
	// Missing lists required methods the core doesn't have.
	Missing []string
}

func (e *CompatError) Error() string {
	if e.Generation {
		return fmt.Sprintf("herdr-core %s does not speak protocol generation %d", e.Version, Generation)
	}
	return fmt.Sprintf("herdr-core %s lacks methods rotor needs: %s", e.Version, strings.Join(e.Missing, ", "))
}

// Client talks to one core socket. The zero value is not usable; use New.
type Client struct {
	path string
	seq  atomic.Uint64
	// Backoff bounds Subscribe's reconnect delay.
	Backoff Backoff
	// HeartbeatTimeout is how long a subscription may stay silent before it is treated as dead and
	// reconnected. The core sends a heartbeat every 15s.
	HeartbeatTimeout time.Duration
}

var _ API = (*Client)(nil)

// New returns a client for the socket at path. It does not connect.
func New(path string) *Client {
	return &Client{path: path, Backoff: DefaultBackoff, HeartbeatTimeout: DefaultHeartbeatTimeout}
}

// Path is the socket path the client talks to.
func (c *Client) Path() string { return c.path }

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type wireError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Kind string `json:"kind"`
		Hint string `json:"hint"`
	} `json:"data"`
}

// message is any line the core sends: a response (id + result or error) or a notification
// (method + params).
type message struct {
	ID     *uint64         `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *wireError      `json:"error"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (w *wireError) err(method string) *Error {
	return &Error{Method: method, Code: w.Code, Message: w.Message, Kind: w.Data.Kind, Hint: w.Data.Hint}
}

// Call sends one request and returns the raw result. A core error comes back as *Error. nil params
// are sent as {}.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	conn, r, err := c.send(ctx, method, params)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return c.readResponse(ctx, r, method)
}

// send checks the socket exists, dials, and writes one request.
func (c *Client) send(ctx context.Context, method string, params any) (net.Conn, *bufio.Reader, error) {
	if raw, ok := params.(json.RawMessage); params == nil || ok && raw == nil {
		params = struct{}{}
	}
	line, err := json.Marshal(request{JSONRPC: "2.0", ID: c.seq.Add(1), Method: method, Params: params})
	if err != nil {
		return nil, nil, fmt.Errorf("hc %s: encode params: %w", method, err)
	}
	if err := checkSocket(c.path); err != nil {
		return nil, nil, err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.path)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: connect %s: %v", ErrNoCore, c.path, err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("hc %s: write: %w", method, err)
	}
	return conn, bufio.NewReaderSize(conn, 64<<10), nil
}

// readMessage reads one line.
func readMessage(r *bufio.Reader) (message, error) {
	line, err := r.ReadBytes('\n')
	if err != nil && (!errors.Is(err, io.EOF) || len(bytes.TrimSpace(line)) == 0) {
		return message{}, err
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return message{}, fmt.Errorf("decode %q: %w", truncate(line, 200), err)
	}
	return m, nil
}

func (c *Client) readResponse(ctx context.Context, r *bufio.Reader, method string) (json.RawMessage, error) {
	for {
		m, err := readMessage(r)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("hc %s: read response: %w", method, err)
		}
		if m.ID == nil && m.Method != "" {
			continue // a stray notification: not ours
		}
		if m.Error != nil {
			return nil, m.Error.err(method)
		}
		if m.Result == nil {
			return nil, fmt.Errorf("hc %s: response has neither result nor error", method)
		}
		return m.Result, nil
	}
}

// call sends a request and decodes the result into out (if non-nil).
func (c *Client) call(ctx context.Context, method string, params, out any) error {
	raw, err := c.Call(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("hc %s: decode result: %w", method, err)
	}
	return nil
}

// Hello performs the handshake for rotor's protocol generation.
func (c *Client) Hello(ctx context.Context) (Hello, error) {
	var h Hello
	err := c.call(ctx, "hello", map[string]any{"generation": Generation}, &h)
	return h, err
}

// CheckCompat says hello and returns a *CompatError if the core refuses rotor's generation or
// lacks a method rotor needs.
func (c *Client) CheckCompat(ctx context.Context) (Hello, error) {
	h, err := c.Hello(ctx)
	if IsKind(err, KindUnsupportedGeneration) {
		st, _ := c.ServerStatus(ctx)
		return h, &CompatError{Version: st.Version, Generation: true}
	}
	if err != nil {
		return h, err
	}
	var missing []string
	for _, m := range RequiredMethods {
		if !slices.Contains(h.Methods, m) {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 {
		return h, &CompatError{Version: h.Version, Missing: missing}
	}
	return h, nil
}

type targetParams struct {
	Terminal string `json:"terminal"`
}

// ServerStatus returns the core's identity, version and terminal counts.
func (c *Client) ServerStatus(ctx context.Context) (ServerStatus, error) {
	var s ServerStatus
	err := c.call(ctx, "server.status", nil, &s)
	return s, err
}

// Run starts a program in a new terminal, always with no_parent.
func (c *Client) Run(ctx context.Context, p RunParams) (Terminal, error) {
	var t Terminal
	err := c.call(ctx, "terminal.run", struct {
		RunParams
		NoParent bool `json:"no_parent"`
	}{p, true}, &t)
	return t, err
}

// Get returns one terminal.
func (c *Client) Get(ctx context.Context, t string) (Terminal, error) {
	var out Terminal
	err := c.call(ctx, "terminal.get", targetParams{t}, &out)
	return out, err
}

// List returns terminals matching p.
func (c *Client) List(ctx context.Context, p ListParams) ([]Terminal, error) {
	var r struct {
		Terminals []Terminal `json:"terminals"`
	}
	err := c.call(ctx, "terminal.list", p, &r)
	return r.Terminals, err
}

// Label sets labels; an empty value removes that label.
func (c *Client) Label(ctx context.Context, t string, labels map[string]string) (Terminal, error) {
	var out Terminal
	err := c.call(ctx, "terminal.label", struct {
		Terminal string            `json:"terminal"`
		Labels   map[string]string `json:"labels"`
	}{t, labels}, &out)
	return out, err
}

// Send pastes text and presses Enter.
func (c *Client) Send(ctx context.Context, p SendParams) (SendResult, error) {
	var r SendResult
	err := c.call(ctx, "terminal.send", p, &r)
	return r, err
}

// Keys presses named keys.
func (c *Client) Keys(ctx context.Context, t string, keys ...string) (KeysResult, error) {
	var r KeysResult
	err := c.call(ctx, "terminal.keys", struct {
		Terminal string   `json:"terminal"`
		Keys     []string `json:"keys"`
	}{t, keys}, &r)
	return r, err
}

// Interrupt presses the stop key and reports the effect.
func (c *Client) Interrupt(ctx context.Context, t string) (InterruptResult, error) {
	var r InterruptResult
	err := c.call(ctx, "terminal.interrupt", targetParams{t}, &r)
	return r, err
}

// Read returns the screen plus lines of history.
func (c *Client) Read(ctx context.Context, t string, lines int) (ReadResult, error) {
	var r ReadResult
	err := c.call(ctx, "terminal.read", struct {
		Terminal string `json:"terminal"`
		Lines    int    `json:"lines"`
	}{t, lines}, &r)
	return r, err
}

// Wait blocks until the program is not working, exits, or prints p.Output.
func (c *Client) Wait(ctx context.Context, p WaitParams) (WaitResult, error) {
	var r WaitResult
	err := c.call(ctx, "terminal.wait", p, &r)
	return r, err
}

// Kill ends the program and returns the finished terminal.
func (c *Client) Kill(ctx context.Context, t string) (Terminal, error) {
	var out Terminal
	err := c.call(ctx, "terminal.kill", targetParams{t}, &out)
	return out, err
}

// Remove forgets a finished terminal.
func (c *Client) Remove(ctx context.Context, t string) error {
	return c.call(ctx, "terminal.rm", targetParams{t}, nil)
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "..."
}
