package herdrtest_test

import (
	"errors"
	"testing"

	"github.com/Charg/rotor/internal/herdr"
	"github.com/Charg/rotor/internal/herdr/herdrtest"
)

func recv(t *testing.T, s herdr.Stream) herdr.Event {
	t.Helper()
	select {
	case ev := <-s.Events():
		return ev
	default:
		t.Fatal("no event pending")
	}
	return herdr.Event{}
}

func none(t *testing.T, s herdr.Stream) {
	t.Helper()
	select {
	case ev := <-s.Events():
		t.Fatalf("unexpected event %+v", ev)
	default:
	}
}

func TestFakeWorkerLifecycle(t *testing.T) {
	ctx := t.Context()
	f := herdrtest.New()
	ws, err := f.CreateWorkspace(ctx, herdr.CreateWorkspaceParams{Label: "rotor", Cwd: "/src"})
	if err != nil {
		t.Fatal(err)
	}
	if ws.Workspace.ID != "w1" || ws.Tab.ID != "w1:t1" || ws.RootPane.ID != "w1:p1" {
		t.Fatalf("ids %s %s %s", ws.Workspace.ID, ws.Tab.ID, ws.RootPane.ID)
	}
	tab, err := f.CreateTab(ctx, herdr.CreateTabParams{WorkspaceID: "w1", Label: "03", Cwd: "/wt"})
	if err != nil {
		t.Fatal(err)
	}
	if tab.Tab.ID != "w1:t2" || tab.RootPane.ID != "w1:p2" || tab.RootPane.Cwd != "/wt" {
		t.Fatalf("tab %+v", tab)
	}

	stream := f.Subscribe(ctx, append(herdr.LifecycleSubscriptions(), herdr.AgentStatusSubscription(tab.RootPane.ID)))
	if ev := recv(t, stream); ev.Kind != herdr.EventConnected || ev.Reconnect {
		t.Fatalf("got %+v", ev)
	}

	if _, err := f.StartAgent(ctx, herdr.StartAgentParams{Name: "w03", Kind: "claude", PaneID: tab.RootPane.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.StartAgent(ctx, herdr.StartAgentParams{Name: "again", Kind: "claude", PaneID: tab.RootPane.ID}); !herdr.IsCode(err, herdr.CodeAgentPaneBusy) {
		t.Fatalf("second start: %v", err)
	}
	if _, err := f.PromptAgent(ctx, herdr.PromptAgentParams{Target: "w03", Text: "go"}); err != nil {
		t.Fatal(err)
	}
	if ev := recv(t, stream); ev.Kind != herdr.EventAgentStatusChanged || ev.AgentStatus != herdr.StatusWorking || ev.PaneID != "w1:p2" {
		t.Fatalf("got %+v", ev)
	}
	if _, err := f.WaitAgent(ctx, herdr.WaitAgentParams{Target: "w03"}); !herdr.IsCode(err, herdr.CodeTimeout) {
		t.Fatalf("wait while working: %v", err)
	}
	if err := f.SetAgentStatus("w03", herdr.StatusBlocked); err != nil {
		t.Fatal(err)
	}
	recv(t, stream)
	if _, err := f.PromptAgent(ctx, herdr.PromptAgentParams{Target: "w03", Text: "go"}); !herdr.IsCode(err, herdr.CodeAgentBlocked) {
		t.Fatalf("prompt while blocked: %v", err)
	}
	if a, err := f.WaitAgent(ctx, herdr.WaitAgentParams{Target: "w03"}); err != nil || a.AgentStatus != herdr.StatusBlocked {
		t.Fatalf("wait: %+v %v", a, err)
	}

	// The root pane of w1:t1 isn't watched for agent status.
	if _, err := f.StartAgent(ctx, herdr.StartAgentParams{Name: "mgmt", Kind: "claude", PaneID: "w1:p1"}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetAgentStatus("mgmt", herdr.StatusWorking); err != nil {
		t.Fatal(err)
	}
	none(t, stream)

	if err := f.CloseTab(ctx, tab.Tab.ID); err != nil {
		t.Fatal(err)
	}
	if ev := recv(t, stream); ev.Kind != herdr.EventTabClosed || ev.TabID != "w1:t2" {
		t.Fatalf("got %+v", ev)
	}
	snap, err := f.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Tabs) != 1 || len(snap.Panes) != 1 || len(snap.Agents) != 1 || snap.Workspaces[0].TabCount != 1 {
		t.Fatalf("snapshot after close: %+v", snap)
	}
	if got := len(f.CallsTo("agent.prompt")); got != 2 {
		t.Errorf("recorded %d prompts, want 2", got)
	}
}

func TestFakeFailAndDisconnect(t *testing.T) {
	ctx := t.Context()
	f := herdrtest.New()
	boom := errors.New("boom")
	f.Fail("workspace.list", boom)
	if _, err := f.ListWorkspaces(ctx); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	f.Fail("workspace.list", nil)
	if _, err := f.ListWorkspaces(ctx); err != nil {
		t.Fatal(err)
	}

	stream := f.Subscribe(ctx, herdr.LifecycleSubscriptions())
	recv(t, stream)
	f.Disconnect()
	if ev := recv(t, stream); ev.Kind != herdr.EventDisconnected {
		t.Fatalf("got %+v", ev)
	}
	if ev := recv(t, stream); ev.Kind != herdr.EventConnected || !ev.Reconnect {
		t.Fatalf("got %+v", ev)
	}
	stream.SetSubscriptions(nil)
	recv(t, stream)
	f.Emit(herdr.Event{Kind: herdr.EventTabClosed, TabID: "w1:t9"})
	none(t, stream)
}
