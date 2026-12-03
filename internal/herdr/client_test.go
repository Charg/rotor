package herdr_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/herdr"
	"github.com/Charg/rotor/internal/herdr/herdrtest"
)

func TestMethods(t *testing.T) {
	agent := map[string]any{
		"name": "rotor-00001-03", "agent": "claude", "agent_status": "idle", "workspace_id": "w1",
		"tab_id": "w1:t2", "pane_id": "w1:p2", "terminal_id": "term_1", "focused": false, "revision": 3,
	}
	wantAgent := herdr.Agent{
		Name: "rotor-00001-03", Agent: "claude", AgentStatus: herdr.StatusIdle, WorkspaceID: "w1",
		TabID: "w1:t2", PaneID: "w1:p2", TerminalID: "term_1", Revision: 3,
	}
	ws := map[string]any{
		"workspace_id": "w1", "number": 1, "label": "rotor", "focused": true, "pane_count": 2,
		"tab_count": 2, "active_tab_id": "w1:t1", "agent_status": "working",
	}
	wantWS := herdr.Workspace{
		ID: "w1", Number: 1, Label: "rotor", Focused: true, PaneCount: 2, TabCount: 2,
		ActiveTabID: "w1:t1", AgentStatus: herdr.StatusWorking,
	}
	tab := map[string]any{
		"tab_id": "w1:t2", "workspace_id": "w1", "number": 2, "label": "03", "focused": false,
		"pane_count": 1, "agent_status": "unknown",
	}
	wantTab := herdr.Tab{ID: "w1:t2", WorkspaceID: "w1", Number: 2, Label: "03", PaneCount: 1, AgentStatus: herdr.StatusUnknown}
	pane := map[string]any{
		"pane_id": "w1:p2", "terminal_id": "term_1", "workspace_id": "w1", "tab_id": "w1:t2",
		"focused": false, "cwd": "/src", "agent_status": "unknown", "revision": 0,
	}
	wantPane := herdr.Pane{ID: "w1:p2", TerminalID: "term_1", WorkspaceID: "w1", TabID: "w1:t2", Cwd: "/src", AgentStatus: herdr.StatusUnknown}
	label := "3"

	tests := []struct {
		name       string
		method     string
		wantParams string
		result     map[string]any
		call       func(context.Context, *herdr.Client) (any, error)
		want       any
	}{
		{
			name: "ping", method: "ping", wantParams: `{}`,
			result: map[string]any{"type": "pong", "version": "0.9.5", "protocol": 22},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.Ping(ctx) },
			want:   herdr.Pong{Version: "0.9.5", Protocol: 22},
		},
		{
			name: "snapshot", method: "session.snapshot", wantParams: `{}`,
			result: map[string]any{"type": "session_snapshot", "snapshot": map[string]any{
				"version": "0.9.5", "protocol": 22, "workspaces": []any{ws}, "tabs": []any{tab},
				"panes": []any{pane}, "layouts": []any{}, "agents": []any{agent},
			}},
			call: func(ctx context.Context, c *herdr.Client) (any, error) { return c.Snapshot(ctx) },
			want: herdr.Snapshot{
				Version: "0.9.5", Protocol: 22, Workspaces: []herdr.Workspace{wantWS},
				Tabs: []herdr.Tab{wantTab}, Panes: []herdr.Pane{wantPane}, Agents: []herdr.Agent{wantAgent},
			},
		},
		{
			name: "workspace.list", method: "workspace.list", wantParams: `{}`,
			result: map[string]any{"type": "workspace_list", "workspaces": []any{ws}},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.ListWorkspaces(ctx) },
			want:   []herdr.Workspace{wantWS},
		},
		{
			name: "workspace.get", method: "workspace.get", wantParams: `{"workspace_id":"w1"}`,
			result: map[string]any{"type": "workspace_info", "workspace": ws},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.GetWorkspace(ctx, "w1") },
			want:   wantWS,
		},
		{
			name: "workspace.create", method: "workspace.create", wantParams: `{"label":"rotor","cwd":"/src"}`,
			result: map[string]any{"type": "workspace_created", "workspace": ws, "tab": tab, "root_pane": pane},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.CreateWorkspace(ctx, herdr.CreateWorkspaceParams{Label: "rotor", Cwd: "/src"})
			},
			want: herdr.Created{Workspace: wantWS, Tab: wantTab, RootPane: wantPane},
		},
		{
			name: "workspace.report_metadata", method: "workspace.report_metadata",
			wantParams: `{"workspace_id":"w1","source":"rotor","tokens":{"done":null,"ready":"3"}}`,
			result:     map[string]any{"type": "ok"},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return nil, c.ReportWorkspaceMetadata(ctx, herdr.MetadataParams{
					WorkspaceID: "w1", Source: "rotor", Tokens: map[string]*string{"ready": &label, "done": nil},
				})
			},
		},
		{
			name: "tab.list all", method: "tab.list", wantParams: `{}`,
			result: map[string]any{"type": "tab_list", "tabs": []any{tab}},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.ListTabs(ctx, "") },
			want:   []herdr.Tab{wantTab},
		},
		{
			name: "tab.create", method: "tab.create",
			wantParams: `{"workspace_id":"w1","label":"03","cwd":"/src","env":{"ROTOR_TICKET":"03"}}`,
			result:     map[string]any{"type": "tab_created", "tab": tab, "root_pane": pane},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.CreateTab(ctx, herdr.CreateTabParams{
					WorkspaceID: "w1", Label: "03", Cwd: "/src", Env: map[string]string{"ROTOR_TICKET": "03"},
				})
			},
			want: herdr.Created{Tab: wantTab, RootPane: wantPane},
		},
		{
			name: "tab.close", method: "tab.close", wantParams: `{"tab_id":"w1:t2"}`,
			result: map[string]any{"type": "ok"},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return nil, c.CloseTab(ctx, "w1:t2") },
		},
		{
			name: "tab.focus", method: "tab.focus", wantParams: `{"tab_id":"w1:t2"}`,
			result: map[string]any{"type": "tab_info", "tab": tab},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.FocusTab(ctx, "w1:t2") },
			want:   wantTab,
		},
		{
			name: "pane.list", method: "pane.list", wantParams: `{"workspace_id":"w1"}`,
			result: map[string]any{"type": "pane_list", "panes": []any{pane}},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.ListPanes(ctx, "w1") },
			want:   []herdr.Pane{wantPane},
		},
		{
			name: "pane.get", method: "pane.get", wantParams: `{"pane_id":"w1:p2"}`,
			result: map[string]any{"type": "pane_info", "pane": pane},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.GetPane(ctx, "w1:p2") },
			want:   wantPane,
		},
		{
			name: "agent.list", method: "agent.list", wantParams: `{}`,
			result: map[string]any{"type": "agent_list", "agents": []any{agent}},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.ListAgents(ctx) },
			want:   []herdr.Agent{wantAgent},
		},
		{
			name: "agent.get", method: "agent.get", wantParams: `{"target":"rotor-00001-03"}`,
			result: map[string]any{"type": "agent_info", "agent": agent},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.GetAgent(ctx, "rotor-00001-03") },
			want:   wantAgent,
		},
		{
			name: "agent.start", method: "agent.start",
			wantParams: `{"name":"rotor-00001-03","kind":"claude","pane_id":"w1:p2","args":["--settings","s.json"],"timeout_ms":60000}`,
			result:     map[string]any{"type": "agent_started", "agent": agent, "argv": []string{"claude"}},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.StartAgent(ctx, herdr.StartAgentParams{
					Name: "rotor-00001-03", Kind: "claude", PaneID: "w1:p2", Args: []string{"--settings", "s.json"}, TimeoutMS: 60000,
				})
			},
			want: wantAgent,
		},
		{
			name: "agent.prompt", method: "agent.prompt",
			wantParams: `{"target":"rotor-00001-03","text":"go","wait":{"until":["working"],"timeout_ms":5000}}`,
			result:     map[string]any{"type": "agent_prompted", "agent": agent},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.PromptAgent(ctx, herdr.PromptAgentParams{
					Target: "rotor-00001-03", Text: "go",
					Wait: &herdr.WaitOptions{Until: []herdr.AgentStatus{herdr.StatusWorking}, TimeoutMS: 5000},
				})
			},
			want: wantAgent,
		},
		{
			name: "agent.focus", method: "agent.focus", wantParams: `{"target":"w1:p2"}`,
			result: map[string]any{"type": "agent_info", "agent": agent},
			call:   func(ctx context.Context, c *herdr.Client) (any, error) { return c.FocusAgent(ctx, "w1:p2") },
			want:   wantAgent,
		},
		{
			name: "agent.wait", method: "agent.wait", wantParams: `{"target":"w1:p2","until":["idle","done"],"timeout_ms":1000}`,
			result: map[string]any{"type": "agent_info", "agent": agent},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.WaitAgent(ctx, herdr.WaitAgentParams{
					Target: "w1:p2", Until: []herdr.AgentStatus{herdr.StatusIdle, herdr.StatusDone}, TimeoutMS: 1000,
				})
			},
			want: wantAgent,
		},
		{
			name: "notification.show", method: "notification.show",
			wantParams: `{"title":"03 needs input","body":"which API?","sound":"request"}`,
			result:     map[string]any{"type": "notification_show", "shown": false, "reason": "disabled"},
			call: func(ctx context.Context, c *herdr.Client) (any, error) {
				return c.ShowNotification(ctx, herdr.NotificationParams{Title: "03 needs input", Body: "which API?", Sound: herdr.SoundRequest})
			},
			want: herdr.NotificationResult{Shown: false, Reason: "disabled"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := herdrtest.NewServer(t)
			srv.Result(tt.method, tt.result)
			got, err := tt.call(t.Context(), herdr.New(srv.Path))
			if err != nil {
				t.Fatal(err)
			}
			if tt.want != nil && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("result\n got %+v\nwant %+v", got, tt.want)
			}
			reqs := srv.Requests()
			if len(reqs) != 1 {
				t.Fatalf("got %d requests, want 1", len(reqs))
			}
			if reqs[0].Method != tt.method || reqs[0].ID == "" {
				t.Errorf("request method %q id %q", reqs[0].Method, reqs[0].ID)
			}
			if string(reqs[0].Params) != tt.wantParams {
				t.Errorf("params\n got %s\nwant %s", reqs[0].Params, tt.wantParams)
			}
		})
	}
}

func TestErrorBody(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Fail("agent.get", herdr.CodeAgentNotFound, "agent target nobody not found")
	_, err := herdr.New(srv.Path).GetAgent(t.Context(), "nobody")
	var he *herdr.Error
	if !errors.As(err, &he) {
		t.Fatalf("got %T %v, want *herdr.Error", err, err)
	}
	if he.Method != "agent.get" || he.Code != herdr.CodeAgentNotFound {
		t.Errorf("got %+v", he)
	}
	if !herdr.IsCode(err, herdr.CodeAgentNotFound) || herdr.IsCode(err, herdr.CodeTimeout) {
		t.Error("IsCode mismatch")
	}
	if want := "herdr agent.get: agent_not_found: agent target nobody not found"; err.Error() != want {
		t.Errorf("message %q, want %q", err, want)
	}
}

func TestUnknownMethodComesBackAsInvalidRequest(t *testing.T) {
	srv := herdrtest.NewServer(t)
	_, err := herdr.New(srv.Path).Call(t.Context(), "nope.nope", nil)
	if !herdr.IsCode(err, herdr.CodeInvalidRequest) {
		t.Fatalf("got %v", err)
	}
}

func TestUnexpectedResultType(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("tab.close", map[string]any{"type": "tab_info"})
	err := herdr.New(srv.Path).CloseTab(t.Context(), "w1:t1")
	if err == nil || !strings.Contains(err.Error(), `unexpected result type "tab_info", want "ok"`) {
		t.Fatalf("got %v", err)
	}
}

func TestCallRaw(t *testing.T) {
	tests := []struct {
		name   string
		params any
		want   string
	}{
		{name: "nil", params: nil, want: `{}`},
		{name: "nil raw", params: json.RawMessage(nil), want: `{}`},
		{name: "raw", params: json.RawMessage(`{"workspace_id":"w1"}`), want: `{"workspace_id":"w1"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := herdrtest.NewServer(t)
			raw, err := herdr.New(srv.Path).Call(t.Context(), "ping", tt.params)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"type":"pong"`) {
				t.Errorf("got %s", raw)
			}
			if got := string(srv.Requests()[0].Params); got != tt.want {
				t.Errorf("sent params %s, want %s", got, tt.want)
			}
		})
	}
}

func TestDialProtocolMismatch(t *testing.T) {
	srv := herdrtest.NewServer(t)
	srv.Result("ping", map[string]any{"type": "pong", "version": "0.10.0", "protocol": 23})
	_, err := herdr.Dial(t.Context(), srv.Path)
	if _, ok := errors.AsType[*herdr.ProtocolError](err); !ok {
		t.Fatalf("got %T %v, want *herdr.ProtocolError", err, err)
	}
	msg := err.Error()
	for _, want := range []string{"protocol 23", "protocol 22", "0.10.0"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not mention %q", msg, want)
		}
	}
}

func TestDialMatchingProtocol(t *testing.T) {
	srv := herdrtest.NewServer(t)
	if _, err := herdr.Dial(t.Context(), srv.Path); err != nil {
		t.Fatal(err)
	}
}

func TestNoServer(t *testing.T) {
	_, err := herdr.New(t.TempDir() + "/missing.sock").Ping(t.Context())
	if err == nil || !strings.Contains(err.Error(), "is the herdr server running?") {
		t.Fatalf("got %v", err)
	}
}

func TestCallHonoursContext(t *testing.T) {
	srv := herdrtest.NewServer(t)
	release := make(chan struct{})
	defer close(release)
	srv.Handle("agent.wait", func(json.RawMessage) (any, error) {
		<-release
		return map[string]any{"type": "agent_info"}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := herdr.New(srv.Path).WaitAgent(ctx, herdr.WaitAgentParams{Target: "x"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want deadline exceeded", err)
	}
}

func TestSocketPath(t *testing.T) {
	tests := []struct {
		name                       string
		socket, xdg, home, session string
		want                       string
	}{
		{name: "explicit", socket: "/run/h.sock", xdg: "/x", want: "/run/h.sock"},
		{name: "xdg", xdg: "/x", home: "/home/u", want: "/x/herdr/herdr.sock"},
		{name: "home", home: "/home/u", want: "/home/u/.config/herdr/herdr.sock"},
		{name: "named session", xdg: "/x", session: "lab", want: "/x/herdr/sessions/lab/herdr.sock"},
		{name: "default session", xdg: "/x", session: "default", want: "/x/herdr/herdr.sock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HERDR_SOCKET_PATH", tt.socket)
			t.Setenv("XDG_CONFIG_HOME", tt.xdg)
			t.Setenv("HOME", tt.home)
			t.Setenv("HERDR_SESSION", tt.session)
			got, err := herdr.SocketPath()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
