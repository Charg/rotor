// Package herdrtest provides an in-memory herdr.API for tests.
package herdrtest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/Charg/rotor/internal/herdr"
)

// Call records one API call: the wire method name and the params it was given (nil for none).
type Call struct {
	Method string
	Params any
}

// Fake is an in-memory herdr server. It assigns IDs the way herdr does (w1, w1:t1, w1:p1), keeps
// workspaces, tabs, panes and agents consistent across calls, and delivers events to Subscribe
// streams according to their subscriptions. Waits never block: WaitAgent answers from the current
// state, or returns a timeout error. All methods are safe for concurrent use.
type Fake struct {
	mu         sync.Mutex
	version    string
	protocol   int
	workspaces []*herdr.Workspace
	tabs       []*herdr.Tab
	panes      []*herdr.Pane
	agents     map[string]*herdr.Agent // by pane ID
	counters   map[string]*counter     // by workspace ID
	nextWS     int
	failures   map[string]error
	calls      []Call
	streams    map[*stream]struct{}
}

type counter struct{ tab, pane int }

var _ herdr.API = (*Fake)(nil)

// New returns an empty fake speaking herdr.Protocol.
func New() *Fake {
	return &Fake{
		version:  "0.0.0-fake",
		protocol: herdr.Protocol,
		agents:   map[string]*herdr.Agent{},
		counters: map[string]*counter{},
		failures: map[string]error{},
		streams:  map[*stream]struct{}{},
	}
}

// SetProtocol makes Ping and Snapshot report another protocol version.
func (f *Fake) SetProtocol(p int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.protocol = p
}

// Fail makes every call to method (e.g. "tab.create") return err, before any effect, until
// Fail(method, nil). Use ErrorCode for a herdr server error.
func (f *Fake) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// ErrorCode returns the error herdr sends for code, as *herdr.Error.
func ErrorCode(method, code, message string) error {
	return &herdr.Error{Method: method, Code: code, Message: message}
}

// Calls returns every call made so far, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// CallsTo returns the params of every call to method, in order.
func (f *Fake) CallsTo(method string) []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []any
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c.Params)
		}
	}
	return out
}

// begin records a call and returns the scripted failure for it, if any. Caller holds f.mu.
func (f *Fake) begin(method string, params any) error {
	f.calls = append(f.calls, Call{Method: method, Params: params})
	return f.failures[method]
}

// SetAgentStatus changes the status of the agent named target (or in pane target) and emits
// pane.agent_status_changed.
func (f *Fake) SetAgentStatus(target string, status herdr.AgentStatus) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.findAgent(target)
	if a == nil {
		return ErrorCode("agent.get", herdr.CodeAgentNotFound, "agent target "+target+" not found")
	}
	f.setStatus(a, status)
	return nil
}

func (f *Fake) setStatus(a *herdr.Agent, status herdr.AgentStatus) {
	a.AgentStatus = status
	a.StateChangeSeq++
	if p := f.pane(a.PaneID); p != nil {
		p.AgentStatus = status
	}
	f.emit(herdr.Event{
		Kind: herdr.EventAgentStatusChanged, WorkspaceID: a.WorkspaceID, PaneID: a.PaneID,
		Agent: a.Agent, AgentStatus: status,
	})
}

// ExitPane simulates the pane's process exiting: its agent goes away and pane_exited is emitted.
// The pane itself stays, as in herdr.
func (f *Fake) ExitPane(paneID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.pane(paneID)
	if p == nil {
		return ErrorCode("pane.get", herdr.CodePaneNotFound, "pane "+paneID+" not found")
	}
	delete(f.agents, paneID)
	p.Agent, p.AgentStatus = "", herdr.StatusUnknown
	f.emit(herdr.Event{Kind: herdr.EventPaneExited, WorkspaceID: p.WorkspaceID, PaneID: p.ID})
	return nil
}

// Emit delivers ev to every stream subscribed to its kind (and pane, for agent status).
func (f *Fake) Emit(ev herdr.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emit(ev)
}

// Disconnect simulates the server dropping every subscription: each stream gets EventDisconnected
// then EventConnected with Reconnect set.
func (f *Fake) Disconnect() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for s := range f.streams {
		s.send(herdr.Event{Kind: herdr.EventDisconnected, Err: fmt.Errorf("herdrtest: disconnected")})
		s.send(herdr.Event{Kind: herdr.EventConnected, Reconnect: true})
	}
}

func (f *Fake) emit(ev herdr.Event) {
	for s := range f.streams {
		if s.wants(ev) {
			s.send(ev)
		}
	}
}

func (f *Fake) workspace(id string) *herdr.Workspace {
	for _, w := range f.workspaces {
		if w.ID == id {
			return w
		}
	}
	return nil
}

func (f *Fake) tab(id string) *herdr.Tab {
	for _, t := range f.tabs {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (f *Fake) pane(id string) *herdr.Pane {
	for _, p := range f.panes {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (f *Fake) findAgent(target string) *herdr.Agent {
	if a, ok := f.agents[target]; ok {
		return a
	}
	for _, a := range f.agents {
		if a.Name == target {
			return a
		}
	}
	return nil
}

// recount refreshes the derived tab and pane counts.
func (f *Fake) recount() {
	for _, w := range f.workspaces {
		w.TabCount, w.PaneCount = 0, 0
	}
	for _, t := range f.tabs {
		t.PaneCount = 0
		if w := f.workspace(t.WorkspaceID); w != nil {
			w.TabCount++
		}
	}
	for _, p := range f.panes {
		if t := f.tab(p.TabID); t != nil {
			t.PaneCount++
		}
		if w := f.workspace(p.WorkspaceID); w != nil {
			w.PaneCount++
		}
	}
}

func (f *Fake) newTab(wsID, label, cwd string) (herdr.Tab, herdr.Pane) {
	c := f.counters[wsID]
	c.tab++
	c.pane++
	if label == "" {
		label = fmt.Sprint(c.tab)
	}
	t := &herdr.Tab{
		ID: fmt.Sprintf("%s:t%d", wsID, c.tab), WorkspaceID: wsID, Number: c.tab, Label: label,
		AgentStatus: herdr.StatusUnknown,
	}
	p := &herdr.Pane{
		ID: fmt.Sprintf("%s:p%d", wsID, c.pane), TerminalID: fmt.Sprintf("term_%s_%d", wsID, c.pane),
		WorkspaceID: wsID, TabID: t.ID, Cwd: cwd, ForegroundCwd: cwd, AgentStatus: herdr.StatusUnknown,
	}
	f.tabs = append(f.tabs, t)
	f.panes = append(f.panes, p)
	f.recount()
	return *t, *p
}

// Ping implements herdr.API.
func (f *Fake) Ping(context.Context) (herdr.Pong, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("ping", nil); err != nil {
		return herdr.Pong{}, err
	}
	return herdr.Pong{Version: f.version, Protocol: f.protocol}, nil
}

// Snapshot implements herdr.API.
func (f *Fake) Snapshot(context.Context) (herdr.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("session.snapshot", nil); err != nil {
		return herdr.Snapshot{}, err
	}
	s := herdr.Snapshot{Version: f.version, Protocol: f.protocol}
	s.Workspaces = derefAll(f.workspaces)
	s.Tabs = derefAll(f.tabs)
	s.Panes = derefAll(f.panes)
	s.Agents = f.agentList()
	return s, nil
}

func derefAll[T any](in []*T) []T {
	out := make([]T, len(in))
	for i, v := range in {
		out[i] = *v
	}
	return out
}

func (f *Fake) agentList() []herdr.Agent {
	out := []herdr.Agent{}
	for _, p := range f.panes {
		if a, ok := f.agents[p.ID]; ok {
			out = append(out, *a)
		}
	}
	return out
}

// ListWorkspaces implements herdr.API.
func (f *Fake) ListWorkspaces(context.Context) ([]herdr.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("workspace.list", nil); err != nil {
		return nil, err
	}
	return derefAll(f.workspaces), nil
}

// GetWorkspace implements herdr.API.
func (f *Fake) GetWorkspace(_ context.Context, id string) (herdr.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("workspace.get", id); err != nil {
		return herdr.Workspace{}, err
	}
	w := f.workspace(id)
	if w == nil {
		return herdr.Workspace{}, ErrorCode("workspace.get", herdr.CodeWorkspaceNotFound, "workspace "+id+" not found")
	}
	return *w, nil
}

// CreateWorkspace implements herdr.API.
func (f *Fake) CreateWorkspace(_ context.Context, p herdr.CreateWorkspaceParams) (herdr.Created, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("workspace.create", p); err != nil {
		return herdr.Created{}, err
	}
	f.nextWS++
	w := &herdr.Workspace{
		ID: fmt.Sprintf("w%d", f.nextWS), Number: f.nextWS, Label: p.Label, AgentStatus: herdr.StatusUnknown,
	}
	f.workspaces = append(f.workspaces, w)
	f.counters[w.ID] = &counter{}
	t, pane := f.newTab(w.ID, "", p.Cwd)
	w.ActiveTabID = t.ID
	return herdr.Created{Workspace: *w, Tab: t, RootPane: pane}, nil
}

// ReportWorkspaceMetadata implements herdr.API. Tokens are stored on the workspace; nil values
// clear them.
func (f *Fake) ReportWorkspaceMetadata(_ context.Context, p herdr.MetadataParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("workspace.report_metadata", p); err != nil {
		return err
	}
	w := f.workspace(p.WorkspaceID)
	if w == nil {
		return ErrorCode("workspace.report_metadata", herdr.CodeWorkspaceNotFound, "workspace "+p.WorkspaceID+" not found")
	}
	if w.Tokens == nil {
		w.Tokens = map[string]string{}
	}
	for k, v := range p.Tokens {
		if v == nil {
			delete(w.Tokens, k)
		} else {
			w.Tokens[k] = *v
		}
	}
	return nil
}

// ListTabs implements herdr.API.
func (f *Fake) ListTabs(_ context.Context, workspaceID string) ([]herdr.Tab, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.list", workspaceID); err != nil {
		return nil, err
	}
	out := []herdr.Tab{}
	for _, t := range f.tabs {
		if workspaceID == "" || t.WorkspaceID == workspaceID {
			out = append(out, *t)
		}
	}
	return out, nil
}

// CreateTab implements herdr.API. An empty WorkspaceID uses the first workspace.
func (f *Fake) CreateTab(_ context.Context, p herdr.CreateTabParams) (herdr.Created, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.create", p); err != nil {
		return herdr.Created{}, err
	}
	wsID := p.WorkspaceID
	if wsID == "" && len(f.workspaces) > 0 {
		wsID = f.workspaces[0].ID
	}
	if f.workspace(wsID) == nil {
		return herdr.Created{}, ErrorCode("tab.create", herdr.CodeWorkspaceNotFound, "workspace "+wsID+" not found")
	}
	t, pane := f.newTab(wsID, p.Label, p.Cwd)
	return herdr.Created{Tab: t, RootPane: pane}, nil
}

// CloseTab implements herdr.API. It removes the tab's panes and agents and emits tab_closed.
func (f *Fake) CloseTab(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.close", id); err != nil {
		return err
	}
	t := f.tab(id)
	if t == nil {
		return ErrorCode("tab.close", herdr.CodeTabNotFound, "tab "+id+" not found")
	}
	f.tabs = slices.DeleteFunc(f.tabs, func(x *herdr.Tab) bool { return x.ID == id })
	f.panes = slices.DeleteFunc(f.panes, func(p *herdr.Pane) bool {
		if p.TabID == id {
			delete(f.agents, p.ID)
			return true
		}
		return false
	})
	f.recount()
	f.emit(herdr.Event{Kind: herdr.EventTabClosed, WorkspaceID: t.WorkspaceID, TabID: id})
	return nil
}

// FocusTab implements herdr.API.
func (f *Fake) FocusTab(_ context.Context, id string) (herdr.Tab, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("tab.focus", id); err != nil {
		return herdr.Tab{}, err
	}
	t := f.tab(id)
	if t == nil {
		return herdr.Tab{}, ErrorCode("tab.focus", herdr.CodeTabNotFound, "tab "+id+" not found")
	}
	for _, o := range f.tabs {
		o.Focused = o == t
	}
	return *t, nil
}

// ListPanes implements herdr.API.
func (f *Fake) ListPanes(_ context.Context, workspaceID string) ([]herdr.Pane, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("pane.list", workspaceID); err != nil {
		return nil, err
	}
	out := []herdr.Pane{}
	for _, p := range f.panes {
		if workspaceID == "" || p.WorkspaceID == workspaceID {
			out = append(out, *p)
		}
	}
	return out, nil
}

// GetPane implements herdr.API.
func (f *Fake) GetPane(_ context.Context, id string) (herdr.Pane, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("pane.get", id); err != nil {
		return herdr.Pane{}, err
	}
	p := f.pane(id)
	if p == nil {
		return herdr.Pane{}, ErrorCode("pane.get", herdr.CodePaneNotFound, "pane "+id+" not found")
	}
	return *p, nil
}

// ListAgents implements herdr.API.
func (f *Fake) ListAgents(context.Context) ([]herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.list", nil); err != nil {
		return nil, err
	}
	return f.agentList(), nil
}

func (f *Fake) getAgent(method, target string) (*herdr.Agent, error) {
	a := f.findAgent(target)
	if a == nil {
		return nil, ErrorCode(method, herdr.CodeAgentNotFound, "agent target "+target+" not found")
	}
	return a, nil
}

// GetAgent implements herdr.API.
func (f *Fake) GetAgent(_ context.Context, target string) (herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.get", target); err != nil {
		return herdr.Agent{}, err
	}
	a, err := f.getAgent("agent.get", target)
	if err != nil {
		return herdr.Agent{}, err
	}
	return *a, nil
}

// StartAgent implements herdr.API. The agent starts idle.
func (f *Fake) StartAgent(_ context.Context, p herdr.StartAgentParams) (herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.start", p); err != nil {
		return herdr.Agent{}, err
	}
	pane := f.pane(p.PaneID)
	if pane == nil {
		return herdr.Agent{}, ErrorCode("agent.start", herdr.CodePaneNotFound, "pane "+p.PaneID+" not found")
	}
	if _, busy := f.agents[p.PaneID]; busy {
		return herdr.Agent{}, ErrorCode("agent.start", herdr.CodeAgentPaneBusy,
			"agent target pane "+p.PaneID+" is not an available shell")
	}
	if f.findAgent(p.Name) != nil {
		return herdr.Agent{}, ErrorCode("agent.start", herdr.CodeInvalidRequest, "agent name "+p.Name+" is in use")
	}
	a := &herdr.Agent{
		Name: p.Name, Agent: p.Kind, AgentStatus: herdr.StatusIdle, WorkspaceID: pane.WorkspaceID,
		TabID: pane.TabID, PaneID: pane.ID, TerminalID: pane.TerminalID, Cwd: pane.Cwd,
		ForegroundCwd: pane.Cwd, InteractiveReady: true,
	}
	f.agents[pane.ID] = a
	pane.Agent, pane.AgentStatus = p.Kind, herdr.StatusIdle
	return *a, nil
}

// PromptAgent implements herdr.API. A blocked agent is refused; otherwise the agent becomes
// working (emitting pane.agent_status_changed).
func (f *Fake) PromptAgent(_ context.Context, p herdr.PromptAgentParams) (herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.prompt", p); err != nil {
		return herdr.Agent{}, err
	}
	a, err := f.getAgent("agent.prompt", p.Target)
	if err != nil {
		return herdr.Agent{}, err
	}
	if a.AgentStatus == herdr.StatusBlocked {
		return herdr.Agent{}, ErrorCode("agent.prompt", herdr.CodeAgentBlocked, "agent "+p.Target+" is blocked")
	}
	if a.AgentStatus != herdr.StatusWorking {
		f.setStatus(a, herdr.StatusWorking)
	}
	return *a, nil
}

// FocusAgent implements herdr.API.
func (f *Fake) FocusAgent(_ context.Context, target string) (herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.focus", target); err != nil {
		return herdr.Agent{}, err
	}
	a, err := f.getAgent("agent.focus", target)
	if err != nil {
		return herdr.Agent{}, err
	}
	for _, o := range f.agents {
		o.Focused = o == a
	}
	return *a, nil
}

// WaitAgent implements herdr.API without blocking: it returns the agent if its status is in
// p.Until (or settled, for an empty Until), and a timeout error otherwise.
func (f *Fake) WaitAgent(_ context.Context, p herdr.WaitAgentParams) (herdr.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("agent.wait", p); err != nil {
		return herdr.Agent{}, err
	}
	a, err := f.getAgent("agent.wait", p.Target)
	if err != nil {
		return herdr.Agent{}, err
	}
	until := p.Until
	if len(until) == 0 {
		until = []herdr.AgentStatus{herdr.StatusIdle, herdr.StatusDone, herdr.StatusBlocked}
	}
	if !slices.Contains(until, a.AgentStatus) {
		return herdr.Agent{}, ErrorCode("agent.wait", herdr.CodeTimeout, "timed out waiting for agent status")
	}
	return *a, nil
}

// ShowNotification implements herdr.API. It always reports the notification shown.
func (f *Fake) ShowNotification(_ context.Context, p herdr.NotificationParams) (herdr.NotificationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("notification.show", p); err != nil {
		return herdr.NotificationResult{}, err
	}
	return herdr.NotificationResult{Shown: true, Reason: "shown"}, nil
}

// Subscribe implements herdr.API. The stream starts with EventConnected and is closed when ctx is
// done. A scripted failure for "events.subscribe" is delivered as one EventDisconnected first.
func (f *Fake) Subscribe(ctx context.Context, subs []herdr.Subscription) herdr.Stream {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &stream{f: f, ch: make(chan herdr.Event, 1024), subs: slices.Clone(subs)}
	if err := f.begin("events.subscribe", subs); err != nil {
		s.send(herdr.Event{Kind: herdr.EventDisconnected, Err: err})
	}
	f.streams[s] = struct{}{}
	s.send(herdr.Event{Kind: herdr.EventConnected})
	context.AfterFunc(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.streams, s)
		close(s.ch)
	})
	return s
}

type stream struct {
	f    *Fake
	ch   chan herdr.Event
	subs []herdr.Subscription // guarded by f.mu
}

func (s *stream) Events() <-chan herdr.Event { return s.ch }

func (s *stream) SetSubscriptions(subs []herdr.Subscription) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.calls = append(s.f.calls, Call{Method: "events.subscribe", Params: slices.Clone(subs)})
	if _, open := s.f.streams[s]; !open {
		return
	}
	s.subs = slices.Clone(subs)
	s.send(herdr.Event{Kind: herdr.EventConnected, Reconnect: true})
}

// send delivers without blocking; the buffer is large enough for any sane test. Caller holds f.mu.
func (s *stream) send(ev herdr.Event) {
	select {
	case s.ch <- ev:
	default:
		panic("herdrtest: event buffer full; drain Stream.Events in the test")
	}
}

// wants reports whether a subscription matches ev. Wire event names map to subscription types by
// their first underscore (pane_exited -> pane.exited).
func (s *stream) wants(ev herdr.Event) bool {
	typ := string(ev.Kind)
	if !strings.Contains(typ, ".") {
		typ = strings.Replace(typ, "_", ".", 1)
	}
	for _, sub := range s.subs {
		if sub.Type == typ && (sub.PaneID == "" || sub.PaneID == ev.PaneID) {
			return true
		}
	}
	return false
}
