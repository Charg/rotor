package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/testutil"
)

// proposalBoard is the action board with done spike 00021, whose report concludes and which keeps
// open proposals P1 and P2 and closed P3, and done spike 00022 from before proposals.
func proposalBoard(t *testing.T, opts Options) *actionBoard {
	t.Helper()
	b := newActionBoard(t, opts)
	spike := "---\nstatus: done\nkind: spike\n---\n# Why is the board slow?\n\n## Questions\n\n1. Why?\n"
	testutil.WriteFile(t, b.root, "jobs/why-00021/spec.md", spike)
	testutil.WriteFile(t, b.root, "jobs/why-00021/report.md",
		"# Report\n\n## Conclusion\n\nReloading every file on each event; cache the parse.\n\n## Q1\n\nfiles.go:61.\n")
	testutil.WriteFile(t, b.root, "jobs/why-00021/proposals/P1-cache-parse.md",
		"---\nkind: feature\ntitle: Cache the parse\nstatus: open\n---\n")
	testutil.WriteFile(t, b.root, "jobs/why-00021/proposals/P2-watch-less.md",
		"---\nkind: chore\ntitle: Watch fewer files\nafter: [P1]\nstatus: open\n---\n")
	testutil.WriteFile(t, b.root, "jobs/why-00021/proposals/P3-rewrite.md",
		"---\ntitle: Rewrite the board\nstatus: closed\noutcome: \"won't do: too big\"\n---\n")
	testutil.WriteFile(t, b.root, "jobs/old-00022/spec.md", strings.Replace(spike, "slow", "fast", 1))
	testutil.WriteFile(t, b.root, "jobs/old-00022/report.md", "# Report\n\nIt is fast.\n")
	b.reload(t)
	return b
}

// A done spike with open proposals is under Needs you, its callout counting them with B, X and e;
// one from before proposals stays under Done.
func TestGoldenProposalCallout(t *testing.T) {
	b := proposalBoard(t, Options{})
	if got := sectionOf(b, 21); got != "Needs you" {
		t.Errorf("spike 00021 under %q, want Needs you", got)
	}
	if got := sectionOf(b, 22); got != "Done" {
		t.Errorf("spike 00022 under %q, want Done", got)
	}
	b.pickJob(t, 21)
	if hints := b.actionHints(); !slices.Equal(hints, []string{"B brainstorm", "X close all", "l log", "e report"}) {
		t.Errorf("hints %v", hints)
	}
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "proposal_callout", out)
	pane := strings.Join(paneLines(t, out, "─ 00021"), "\n")
	for _, w := range []string{"2 proposals to triage", "Reloading every file on each event; cache the parse.", "B brainstorm · X close all · e report"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
	b.pickJob(t, 22)
	if hints := b.actionHints(); slices.Contains(hints, "X close all") || slices.Contains(hints, "B brainstorm") {
		t.Errorf("old spike hints %v", hints)
	}
}

// The expanded pane lists the proposals with status and outcome.
func TestGoldenProposalExpanded(t *testing.T) {
	b := proposalBoard(t, Options{})
	b.pickJob(t, 21)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	out := b.Render()
	golden(t, "proposal_expanded", out)
	pane := strings.Join(paneLines(t, out, "─ 00021"), "\n")
	for _, w := range []string{"Proposals", "2 open of 3", "P1 open feature Cache the parse", "P2 open chore Watch fewer files",
		"P3 closed feature Rewrite the board · won't do: too big"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
}

// A done spike's card shows its conclusion.
func TestProposalCardConclusion(t *testing.T) {
	b := proposalBoard(t, Options{})
	card := ansi.Strip(strings.Join(b.jobCard(b.files.Jobs[21], 80), "\n"))
	if !strings.Contains(card, "Reloading every file on each event") {
		t.Errorf("card:\n%s", card)
	}
	b.pickJob(t, 21)
	b.keys(t, "enter")
	if s := b.screen(); !strings.Contains(s, "conclusion Reloading every file on each event; cache the parse.") {
		t.Errorf("view:\n%s", s)
	}
}

// X closes every open proposal with one note, and the spike leaves Needs you for Done.
func TestProposalCloseAll(t *testing.T) {
	b := proposalBoard(t, Options{})
	b.pickJob(t, 21)
	b.keys(t, "X")
	if b.mode != modeCloseAll {
		t.Fatal("X: no close-all form")
	}
	if s := b.screen(); !strings.Contains(s, "close every open proposal of 00021") || !strings.Contains(s, "closes all 2 proposals") {
		t.Errorf("form:\n%s", s)
	}
	b.keys(t, "ctrl+s")
	if b.mode != modeCloseAll || !strings.Contains(b.screen(), "give a note") {
		t.Fatal("empty note accepted")
	}
	b.typeText(t, "won't do: fast enough")
	b.keys(t, "ctrl+s")
	if b.mode != modeBoard {
		t.Fatal("form still open")
	}
	b.wantNotice(t, "00021: closed 2 proposals: won't do: fast enough", false)
	ps, err := proposal.Load(b.root + "/jobs/why-00021/proposals")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps[:2] {
		if p.Status != proposal.Closed || p.Outcome != "won't do: fast enough" {
			t.Errorf("%s: %s %q", p.ID, p.Status, p.Outcome)
		}
	}
	if ps[2].Outcome != "won't do: too big" {
		t.Errorf("P3 outcome changed: %q", ps[2].Outcome)
	}
	evs, _ := events.Read(b.root)
	if last := evs[len(evs)-1]; last.Ticket != "00021/P2" || last.Detail != "proposal closed: won't do: fast enough" || last.Actor != "human" {
		t.Errorf("event = %+v", last)
	}
	b.reload(t)
	if got := sectionOf(b, 21); got != "Done" {
		t.Errorf("spike 00021 under %q after X, want Done", got)
	}
	b.pickJob(t, 21)
	b.keys(t, "X")
	if b.mode != modeBoard {
		t.Error("close-all form with nothing open")
	}
	b.wantNotice(t, "has no open proposals", true)
}

func TestProposalCloseAllReadOnly(t *testing.T) {
	b := proposalBoard(t, Options{ReadOnly: true})
	b.pickJob(t, 21)
	b.keys(t, "X")
	if b.mode != modeBoard {
		t.Fatal("close-all form on a read-only board")
	}
	b.wantNotice(t, "X: read-only board", true)
	if ps, _ := proposal.Load(b.root + "/jobs/why-00021/proposals"); len(proposal.OpenOf(ps)) != 2 {
		t.Errorf("open after a refused X: %d", len(proposal.OpenOf(ps)))
	}
}
