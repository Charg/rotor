// Package herdr is a client for herdr's unix-socket JSON API.
//
// The wire format is newline-delimited JSON. Each request opens its own connection, sends one
// {"id","method","params"} line and reads one {"id","result"} or {"id","error"} line back; the
// server closes the connection after replying. events.subscribe is the exception: after the
// subscription_started reply the connection stays open and carries one event per line.
package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
)

// Protocol is the herdr API protocol version this client speaks.
const Protocol = 22

// API is the part of herdr rotor uses. *Client implements it against a live server and
// herdrtest.Fake implements it in memory.
type API interface {
	Ping(ctx context.Context) (Pong, error)
	Snapshot(ctx context.Context) (Snapshot, error)

	ListWorkspaces(ctx context.Context) ([]Workspace, error)
	GetWorkspace(ctx context.Context, id string) (Workspace, error)
	CreateWorkspace(ctx context.Context, p CreateWorkspaceParams) (Created, error)
	ReportWorkspaceMetadata(ctx context.Context, p MetadataParams) error

	ListTabs(ctx context.Context, workspaceID string) ([]Tab, error)
	CreateTab(ctx context.Context, p CreateTabParams) (Created, error)
	CloseTab(ctx context.Context, id string) error
	FocusTab(ctx context.Context, id string) (Tab, error)

	ListPanes(ctx context.Context, workspaceID string) ([]Pane, error)
	GetPane(ctx context.Context, id string) (Pane, error)

	ListAgents(ctx context.Context) ([]Agent, error)
	GetAgent(ctx context.Context, target string) (Agent, error)
	StartAgent(ctx context.Context, p StartAgentParams) (Agent, error)
	PromptAgent(ctx context.Context, p PromptAgentParams) (Agent, error)
	FocusAgent(ctx context.Context, target string) (Agent, error)
	WaitAgent(ctx context.Context, p WaitAgentParams) (Agent, error)

	ShowNotification(ctx context.Context, p NotificationParams) (NotificationResult, error)

	// Subscribe streams events until ctx is done, reconnecting as needed. See Stream.
	Subscribe(ctx context.Context, subs []Subscription) Stream
}

// Error codes herdr returns that callers commonly branch on.
const (
	CodeInvalidRequest    = "invalid_request"
	CodeTimeout           = "timeout"
	CodeWorkspaceNotFound = "workspace_not_found"
	CodeTabNotFound       = "tab_not_found"
	CodePaneNotFound      = "pane_not_found"
	CodeAgentNotFound     = "agent_not_found"
	CodeAgentBlocked      = "agent_blocked"
	CodeAgentPaneBusy     = "agent_pane_busy"
	CodeAgentNotReady     = "agent_not_ready"
)

// Error is an error body returned by the herdr server.
type Error struct {
	Method  string `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("herdr %s: %s: %s", e.Method, e.Code, e.Message)
}

// IsCode reports whether err is a herdr server error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// ProtocolError means the server speaks a different protocol version than this client.
type ProtocolError struct {
	Server        int
	ServerVersion string
}

func (e *ProtocolError) Error() string {
	return fmt.Sprintf("herdr protocol mismatch: server (herdr %s) speaks protocol %d, rotor speaks protocol %d",
		e.ServerVersion, e.Server, Protocol)
}

// Client talks to one herdr server socket. The zero value is not usable; use New or Dial.
type Client struct {
	path string
	seq  atomic.Uint64
	// Backoff bounds Subscribe's reconnect delay.
	Backoff Backoff
}

var _ API = (*Client)(nil)

// New returns a client for the socket at path. It does not connect.
func New(path string) *Client {
	return &Client{path: path, Backoff: DefaultBackoff}
}

// Dial returns a client for the socket at path after checking that the server is reachable and
// speaks Protocol.
func Dial(ctx context.Context, path string) (*Client, error) {
	c := New(path)
	if err := c.CheckProtocol(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// Path is the socket path the client talks to.
func (c *Client) Path() string { return c.path }

// CheckProtocol pings the server and returns a *ProtocolError if it speaks another version.
func (c *Client) CheckProtocol(ctx context.Context) error {
	p, err := c.Ping(ctx)
	if err != nil {
		return err
	}
	if p.Protocol != Protocol {
		return &ProtocolError{Server: p.Protocol, ServerVersion: p.Version}
	}
	return nil
}

type request struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params"`
}

type response struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *Error          `json:"error"`
}

// Call sends one request and returns the raw result object (including its "type" field). A
// server error body comes back as *Error. nil params are sent as {}.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	conn, dec, err := c.send(ctx, method, params)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return c.readResponse(ctx, dec, method)
}

// send dials, writes one request, and returns the connection with a decoder over it.
func (c *Client) send(ctx context.Context, method string, params any) (net.Conn, *json.Decoder, error) {
	if raw, ok := params.(json.RawMessage); params == nil || ok && raw == nil {
		params = struct{}{} // herdr rejects null params
	}
	req := request{ID: "rotor:" + strconv.FormatUint(c.seq.Add(1), 10), Method: method, Params: params}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("herdr %s: encode params: %w", method, err)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.path)
	if err != nil {
		return nil, nil, fmt.Errorf("herdr: connect %s: %w (is the herdr server running?)", c.path, err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("herdr %s: write: %w", method, err)
	}
	return conn, json.NewDecoder(conn), nil
}

func (c *Client) readResponse(ctx context.Context, dec *json.Decoder, method string) (json.RawMessage, error) {
	var resp response
	if err := dec.Decode(&resp); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("herdr %s: read response: %w", method, err)
	}
	if resp.Error != nil {
		resp.Error.Method = method
		return nil, resp.Error
	}
	if resp.Result == nil {
		return nil, fmt.Errorf("herdr %s: response has neither result nor error", method)
	}
	return resp.Result, nil
}

// call sends a request and decodes the result into out, checking its "type" tag.
func (c *Client) call(ctx context.Context, method string, params any, wantType string, out any) error {
	raw, err := c.Call(ctx, method, params)
	if err != nil {
		return err
	}
	return decodeResult(method, raw, wantType, out)
}

func decodeResult(method string, raw json.RawMessage, wantType string, out any) error {
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &tag); err != nil {
		return fmt.Errorf("herdr %s: decode result: %w", method, err)
	}
	if tag.Type != wantType {
		return fmt.Errorf("herdr %s: unexpected result type %q, want %q", method, tag.Type, wantType)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("herdr %s: decode result: %w", method, err)
	}
	return nil
}

type workspaceTarget struct {
	WorkspaceID string `json:"workspace_id"`
}

type optionalWorkspace struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
}

type tabTarget struct {
	TabID string `json:"tab_id"`
}

type paneTarget struct {
	PaneID string `json:"pane_id"`
}

type agentTarget struct {
	Target string `json:"target"`
}

type agentResult struct {
	Agent Agent `json:"agent"`
}

// Ping returns the server's version and protocol.
func (c *Client) Ping(ctx context.Context) (Pong, error) {
	var p Pong
	err := c.call(ctx, "ping", nil, "pong", &p)
	return p, err
}

// Snapshot returns the whole live session.
func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	var r struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	err := c.call(ctx, "session.snapshot", nil, "session_snapshot", &r)
	return r.Snapshot, err
}

// ListWorkspaces lists every workspace.
func (c *Client) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	var r struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	err := c.call(ctx, "workspace.list", nil, "workspace_list", &r)
	return r.Workspaces, err
}

// GetWorkspace returns one workspace.
func (c *Client) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	var r struct {
		Workspace Workspace `json:"workspace"`
	}
	err := c.call(ctx, "workspace.get", workspaceTarget{id}, "workspace_info", &r)
	return r.Workspace, err
}

// CreateWorkspace creates a workspace with one tab and returns all three new handles.
func (c *Client) CreateWorkspace(ctx context.Context, p CreateWorkspaceParams) (Created, error) {
	var r Created
	err := c.call(ctx, "workspace.create", p, "workspace_created", &r)
	return r, err
}

// ReportWorkspaceMetadata sets sidebar tokens on a workspace.
func (c *Client) ReportWorkspaceMetadata(ctx context.Context, p MetadataParams) error {
	if p.Tokens == nil {
		p.Tokens = map[string]*string{}
	}
	return c.call(ctx, "workspace.report_metadata", p, "ok", nil)
}

// ListTabs lists tabs, in one workspace or (empty workspaceID) all of them.
func (c *Client) ListTabs(ctx context.Context, workspaceID string) ([]Tab, error) {
	var r struct {
		Tabs []Tab `json:"tabs"`
	}
	err := c.call(ctx, "tab.list", optionalWorkspace{workspaceID}, "tab_list", &r)
	return r.Tabs, err
}

// CreateTab creates a tab with one shell pane. Created.Workspace is left empty.
func (c *Client) CreateTab(ctx context.Context, p CreateTabParams) (Created, error) {
	var r Created
	err := c.call(ctx, "tab.create", p, "tab_created", &r)
	return r, err
}

// CloseTab closes a tab and every pane in it.
func (c *Client) CloseTab(ctx context.Context, id string) error {
	return c.call(ctx, "tab.close", tabTarget{id}, "ok", nil)
}

// FocusTab focuses a tab in the UI.
func (c *Client) FocusTab(ctx context.Context, id string) (Tab, error) {
	var r struct {
		Tab Tab `json:"tab"`
	}
	err := c.call(ctx, "tab.focus", tabTarget{id}, "tab_info", &r)
	return r.Tab, err
}

// ListPanes lists panes, in one workspace or (empty workspaceID) all of them.
func (c *Client) ListPanes(ctx context.Context, workspaceID string) ([]Pane, error) {
	var r struct {
		Panes []Pane `json:"panes"`
	}
	err := c.call(ctx, "pane.list", optionalWorkspace{workspaceID}, "pane_list", &r)
	return r.Panes, err
}

// GetPane returns one pane.
func (c *Client) GetPane(ctx context.Context, id string) (Pane, error) {
	var r struct {
		Pane Pane `json:"pane"`
	}
	err := c.call(ctx, "pane.get", paneTarget{id}, "pane_info", &r)
	return r.Pane, err
}

// ListAgents lists every recognised agent.
func (c *Client) ListAgents(ctx context.Context) ([]Agent, error) {
	var r struct {
		Agents []Agent `json:"agents"`
	}
	err := c.call(ctx, "agent.list", nil, "agent_list", &r)
	return r.Agents, err
}

// GetAgent returns the agent with the given name, or hosted by the given pane ID.
func (c *Client) GetAgent(ctx context.Context, target string) (Agent, error) {
	var r agentResult
	err := c.call(ctx, "agent.get", agentTarget{target}, "agent_info", &r)
	return r.Agent, err
}

// StartAgent starts an agent in an idle shell pane and returns once herdr sees it ready.
func (c *Client) StartAgent(ctx context.Context, p StartAgentParams) (Agent, error) {
	var r agentResult
	err := c.call(ctx, "agent.start", p, "agent_started", &r)
	return r.Agent, err
}

// PromptAgent submits text to an agent.
func (c *Client) PromptAgent(ctx context.Context, p PromptAgentParams) (Agent, error) {
	var r agentResult
	err := c.call(ctx, "agent.prompt", p, "agent_prompted", &r)
	return r.Agent, err
}

// FocusAgent focuses the agent's pane in the UI.
func (c *Client) FocusAgent(ctx context.Context, target string) (Agent, error) {
	var r agentResult
	err := c.call(ctx, "agent.focus", agentTarget{target}, "agent_info", &r)
	return r.Agent, err
}

// WaitAgent blocks until the agent reaches one of p.Until (or settles). A herdr-side timeout
// comes back as an *Error with CodeTimeout.
func (c *Client) WaitAgent(ctx context.Context, p WaitAgentParams) (Agent, error) {
	var r agentResult
	err := c.call(ctx, "agent.wait", p, "agent_info", &r)
	return r.Agent, err
}

// ShowNotification shows a desktop/UI notification.
func (c *Client) ShowNotification(ctx context.Context, p NotificationParams) (NotificationResult, error) {
	var r NotificationResult
	err := c.call(ctx, "notification.show", p, "notification_show", &r)
	return r, err
}
