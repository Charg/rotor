package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/ticket"
)

// autoBoard has merging jobs under local_accept auto, one per auto-accept state seeded in their
// merge records: none yet (00001), landing (00002), busy (00003), verifying (00004), retrying (00005),
// push failed (00006), a lost verify (00007), and a record of an earlier stay (00008).
func autoBoard(t *testing.T, accept string) *Model {
	t.Helper()
	autos := map[int]merge.AutoLand{
		2: {Round: 1, State: merge.AutoLanding},
		3: {Round: 1, State: merge.AutoBusy, Detail: "the main checkout has uncommitted changes"},
		4: {Round: 1, State: merge.AutoVerifying, Verify: &merge.LandingVerify{Target: "abc", State: merge.VerifyRunning}},
		5: {Round: 1, State: merge.AutoRetrying},
		6: {Round: 1, State: merge.AutoPushFailed, Detail: "remote: main is frozen\nmore"},
		7: {Round: 1, State: merge.AutoVerifying, Verify: &merge.LandingVerify{Target: "abc", State: merge.VerifyLost}},
		8: {Round: 0, State: merge.AutoPushFailed, Detail: "old"},
		9: {Round: 1, State: merge.AutoUnapproved, Detail: "rotor/00009-f's tip abc isn't the approved commit def"},
	}
	var all []*ticket.Ticket
	fs := map[int]*job.Job{}
	var evs []events.Event
	for serial := 1; serial <= 9; serial++ {
		tt := tk(t, serial, 1, "f", "Only", "done", "", fmt.Sprintf(body, "01"))
		all = append(all, tt)
		fs[serial] = spec(t, serial, "f", fmt.Sprintf("Job %d", serial), "status: merging\n", tt)
		evs = append(evs, events.Event{TS: now.Add(-time.Hour), Ticket: job.FormatSerial(serial), From: "review", To: "merging"})
	}
	f := files(all...)
	f.Jobs = fs
	f.Events = evs
	f.Autos = autos
	cfg := config.Default("/repo")
	cfg.MergePolicy, cfg.LocalPush, cfg.LocalAccept = config.MergeLocal, true, accept
	m := newModel(hctest.New(), Options{Config: cfg})
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m
}

func TestAutoAcceptCardStates(t *testing.T) {
	m := autoBoard(t, config.AcceptAuto)
	for serial, want := range map[int]string{
		1: "auto-landing",
		2: "auto-landing",
		3: "waiting: checkout busy",
		4: "verifying",
		5: "retrying push",
		6: "push failed: remote: main is frozen",
		7: "verifying: ended without a verdict",
		8: "auto-landing",
	} {
		card := cardText(m, m.files.Jobs[serial])
		if !strings.Contains(card, want) {
			t.Errorf("card %05d lacks %q:\n%s", serial, want, card)
		}
		if strings.Contains(card, "more") || strings.Contains(card, "no worker") {
			t.Errorf("card %05d:\n%s", serial, card)
		}
	}
	// Tones: busy waits on a person, a failed push and a lost verify are errors.
	for serial, style := range map[int]string{
		3: stHeld.Render("x"), 6: stErrText.Render("x"), 7: stErrText.Render("x"), 4: phaseStyles[hc.PhaseWorking].Render("x"),
	} {
		prefix, _, _ := strings.Cut(style, "x")
		if line, _ := m.cardState(m.files.Jobs[serial]); !strings.HasPrefix(line, prefix) {
			t.Errorf("%05d auto line %q isn't styled %q", serial, line, prefix)
		}
	}
}

// The detail pane's status line names the auto-accept state, and m still offers a person's accept.
func TestAutoAcceptDetailAndMergeKey(t *testing.T) {
	m := autoBoard(t, config.AcceptAuto)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	m.sel = ticket.JobID(6)
	if out := ansi.Strip(m.Render()); !strings.Contains(out, "auto-accept ✗ push failed: remote: main is frozen") {
		t.Errorf("status line lacks the auto-accept state:\n%s", out)
	}
	if hints := m.actionHints(); !slices.Contains(hints, "m merge") {
		t.Errorf("hints %q lack m merge", hints)
	}
}

// Under a person's accept nothing auto shows.
func TestAutoAcceptOffShowsNothing(t *testing.T) {
	m := autoBoard(t, config.AcceptHuman)
	for serial := 1; serial <= 9; serial++ {
		if card := cardText(m, m.files.Jobs[serial]); strings.Contains(card, "auto-landing") || strings.Contains(card, "push failed") {
			t.Errorf("card %05d:\n%s", serial, card)
		}
	}
}

// An unapproved hold and a refused push wait on a person: they are callouts, with m merge. The
// other states aren't.
func TestAutoAcceptCallouts(t *testing.T) {
	m := autoBoard(t, config.AcceptAuto)
	for serial, want := range map[int]string{
		6: "auto-accept push failed: remote: main is frozen",
		9: "auto-accept held: rotor/00009-f's tip abc isn't the approved commit def",
	} {
		m.sel = ticket.JobID(serial)
		c, ok := m.jobCallout(m.files.Jobs[serial])
		if !ok || !strings.Contains(c.text, want) || !slices.Contains(c.keys, "m merge") {
			t.Errorf("job %d callout %+v (%v), want %q with m merge", serial, c, ok, want)
		}
	}
	for _, serial := range []int{2, 3, 4, 5, 8} {
		m.sel = ticket.JobID(serial)
		if c, ok := m.jobCallout(m.files.Jobs[serial]); ok {
			t.Errorf("job %d: unexpected callout %+v", serial, c)
		}
	}
	m = autoBoard(t, config.AcceptHuman)
	m.sel = ticket.JobID(9)
	if c, ok := m.jobCallout(m.files.Jobs[9]); ok {
		t.Errorf("auto-accept off: callout %+v", c)
	}
}
