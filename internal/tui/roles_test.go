package tui

import (
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/hc"
)

// roleBoard is an action board whose fake core also runs the project's terminals with roles, one
// per role given, and whose mirror has them.
func roleBoard(t *testing.T, opts Options, roles ...string) (*actionBoard, map[string]string) {
	t.Helper()
	b := newActionBoard(t, opts)
	addrs := map[string]string{}
	for _, role := range roles {
		term, err := b.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: role}})
		if err != nil {
			t.Fatal(err)
		}
		_ = b.core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
		addrs[role] = term.Address
	}
	// A planner of another project is never focused.
	if _, err := b.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "other", hc.LabelRole: hc.RolePlanner}}); err != nil {
		t.Fatal(err)
	}
	drain(t, b.Model, b.core.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}}))
	return b, addrs
}

func TestGoFocusesRoleTerminals(t *testing.T) {
	var attached []string
	b, addrs := roleBoard(t, Options{Attach: func(addr string) tea.Cmd {
		attached = append(attached, addr)
		return nil
	}}, hc.RoleMgmt, hc.RolePlanner)

	b.keys(t, "g", "p")
	if got := b.app.Focused(); !slices.Equal(got, []string{addrs[hc.RolePlanner]}) {
		t.Errorf("g p focused %v, want the planner %s", got, addrs[hc.RolePlanner])
	}
	b.wantNotice(t, "focused planner "+addrs[hc.RolePlanner], false)

	b.keys(t, "g", "m")
	if got := b.app.Focused(); !slices.Equal(got, []string{addrs[hc.RolePlanner], addrs[hc.RoleMgmt]}) {
		t.Errorf("g m focused %v, want the mgmt %s next", got, addrs[hc.RoleMgmt])
	}
	b.wantNotice(t, "focused mgmt "+addrs[hc.RoleMgmt], false)

	// No window: attach instead, as f does.
	b.app.SetUnavailable(true)
	b.keys(t, "g", "p")
	if !slices.Equal(attached, []string{addrs[hc.RolePlanner]}) {
		t.Errorf("attached %v", attached)
	}
	if b.goPending {
		t.Error("g still pending after g p")
	}
}

func TestGoMissingPlanner(t *testing.T) {
	b, _ := roleBoard(t, Options{}, hc.RoleMgmt)
	b.keys(t, "g", "p")
	b.wantNotice(t, "no planner terminal: run rotor init", true)
	if got := b.app.Focused(); len(got) != 0 {
		t.Errorf("focused %v with no planner", got)
	}
}

func TestGoCancelled(t *testing.T) {
	b, _ := roleBoard(t, Options{}, hc.RoleMgmt, hc.RolePlanner)
	b.pickFeature(t, 1)
	sel := b.sel

	// esc cancels the pending g and does nothing else.
	b.keys(t, "g", "esc")
	if b.goPending || len(b.app.Focused()) != 0 || b.notice != "" || b.sel != sel {
		t.Errorf("g esc: pending %v, focused %v, notice %q, sel %s", b.goPending, b.app.Focused(), b.notice, b.sel)
	}
	// The next key is an ordinary one again.
	b.keys(t, "p")
	if len(b.app.Focused()) != 0 {
		t.Errorf("p after g esc focused %v", b.app.Focused())
	}
	b.keys(t, "p") // resume

	// Any other key cancels too, without acting.
	b.keys(t, "g", "x")
	if b.goPending || b.mode != modeBoard {
		t.Errorf("g x: pending %v, mode %v", b.goPending, b.mode)
	}

	// g alone times out; a stale timeout doesn't cancel a later g.
	send(t, b.Model, key("g"))
	first := b.goSeq
	send(t, b.Model, goTimeoutMsg{seq: first})
	if b.goPending {
		t.Error("g did not time out")
	}
	b.keys(t, "g")
	send(t, b.Model, goTimeoutMsg{seq: first})
	if !b.goPending {
		t.Error("a stale timeout cancelled a later g")
	}
	b.keys(t, "m")
	if len(b.app.Focused()) != 1 {
		t.Errorf("focused %v after the later g m", b.app.Focused())
	}
}

func TestGoFooter(t *testing.T) {
	b, _ := roleBoard(t, Options{}, hc.RoleMgmt, hc.RolePlanner)
	b.keys(t, "g")
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "go-pending", out)

	// Clicking a hint is its second key.
	x, y := at(t, b.Model, "g p planner", 0)
	click(t, b.Model, x+1, y)
	if got := b.app.Focused(); len(got) != 1 {
		t.Errorf("clicking g p planner focused %v", got)
	}
}

func TestGoReadOnly(t *testing.T) {
	b, addrs := roleBoard(t, Options{ReadOnly: true}, hc.RoleMgmt, hc.RolePlanner)
	b.keys(t, "g", "p")
	if got := b.app.Focused(); !slices.Equal(got, []string{addrs[hc.RolePlanner]}) {
		t.Errorf("read-only g p focused %v", got)
	}
}

func TestClickMgmtState(t *testing.T) {
	b, addrs := roleBoard(t, Options{}, hc.RoleMgmt)
	f := b.files
	f.Escalations = []escalate.Pending{{Event: escalate.Failed, Subject: "00001", Queued: now.Add(-time.Minute)}}
	send(t, b.Model, FilesMsg{Files: f})
	x, y := at(t, b.Model, "mgmt idle", 0)
	click(t, b.Model, x+1, y)
	if got := b.app.Focused(); !slices.Equal(got, []string{addrs[hc.RoleMgmt]}) {
		t.Errorf("clicking the mgmt state focused %v", got)
	}
}
