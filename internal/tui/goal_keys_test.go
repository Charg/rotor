package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
)

// goalKeysBoard is an actionBoard with goals on disk: port (active, $100, a collected tick 3 with
// session s-3, job 00002), fin and fin2 (the director proposes them done) and stop (paused).
// Its pager and transcript finder are fakes: paged collects what l pages.
func goalKeysBoard(t *testing.T, opts Options) (b *actionBoard, paged *[]string) {
	t.Helper()
	paged = &[]string{}
	tr := filepath.Join(t.TempDir(), "s-3.jsonl")
	if err := os.WriteFile(tr, []byte("{\"type\":\"user\",\"message\":{\"content\":\"tick 3: go\"}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.Page = func(title, text string) tea.Cmd {
		*paged = append(*paged, title+"\n"+text)
		return nil
	}
	opts.Transcript = func(id string) (string, error) {
		if id != "s-3" {
			t.Errorf("transcript of %s", id)
		}
		return tr, nil
	}
	cfg := config.Default("/src/proj")
	cfg.Project = "rotor"
	opts.Config = cfg
	b = newActionBoard(t, opts)
	g := func(slug, fm string) {
		testutil.WriteFile(t, b.root, "goals/"+slug+"/goal.md", "---\n"+fm+"done_when: \"all of it\"\nbudget:\n  total: 100\n---\n# "+slug+"\n")
	}
	g("port", "status: active\n")
	g("fin", "status: confirm\n")
	g("fin2", "status: confirm\n")
	g("stop", "status: held\nhold: paused\n")
	testutil.WriteFile(t, b.root, "state/director/port/ticks/0003.json", "{\"n\":3,\"state\":\"done\",\"session\":\"s-3\",\"summary\":\"did it\"}\n")
	testutil.WriteFile(t, b.root, "jobs/lexer-00002/spec.md", "---\nstatus: ready\ngoal: port\n---\n# Lexer\n")
	b.reload(t)
	b.keys(t, "g", "g")
	if !b.goalsOpen {
		t.Fatal("g g didn't open the Goals view")
	}
	return b, paged
}

// pickGoal selects goal slug in the Goals view.
func (b *actionBoard) pickGoal(t *testing.T, slug string) {
	t.Helper()
	b.goalSel = slug
	b.fixGoalSel()
	if g := b.selectedGoal(); g == nil || g.Goal.Slug != slug {
		t.Fatalf("can't select goal %s", slug)
	}
}

func (b *actionBoard) goalStatus(t *testing.T, slug string) *goal.Goal {
	t.Helper()
	g, err := goal.Load(b.root, slug)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The footer lists a goal's keys by its status and its selected tick, and the help overlay lists
// every Goals view key.
func TestGoalHints(t *testing.T) {
	b, _ := goalKeysBoard(t, Options{})
	for slug, want := range map[string][]string{
		"port": {"p pause", "b budget", "n note", "l transcript", "c fork", "J jobs"},
		"fin":  {"a accept", "r reopen", "b budget", "n note"},
		"stop": {"p resume", "b budget", "n note"},
	} {
		b.pickGoal(t, slug)
		if got := b.goalHints(b.selectedGoal()); !slices.Equal(got, want) {
			t.Errorf("%s: hints %v, want %v", slug, got, want)
		}
		foot := ansi.Strip(b.footer(400, 10))
		for _, h := range want {
			if !strings.Contains(foot, h) {
				t.Errorf("%s: footer lacks %q: %s", slug, h, foot)
			}
		}
	}
	var help []string
	for _, g := range b.helpGroups() {
		if g.title == "Goal" {
			help = g.hints
		}
	}
	for _, h := range []string{"n note", "p pause/resume", "a accept", "r reopen", "b budget", "l transcript", "c fork tick", "s tick screen", "J goal's jobs"} {
		if !slices.Contains(help, h) {
			t.Errorf("help's Goal group lacks %q: %v", h, help)
		}
	}
}

// n adds a steering note, b sets the budget, p pauses and resumes, a accepts (after y), r reopens
// with a note: each through internal/action.
func TestGoalKeysMove(t *testing.T) {
	b, _ := goalKeysBoard(t, Options{})
	b.pickGoal(t, "port")

	b.keys(t, "n")
	if b.mode != modeGoalNote || !strings.Contains(b.screen(), "note to goal port") {
		t.Fatalf("n: mode %v\n%s", b.mode, b.screen())
	}
	b.keys(t, "ctrl+s")
	if b.mode != modeGoalNote || !strings.Contains(b.screen(), "empty") {
		t.Fatalf("empty note not refused:\n%s", b.screen())
	}
	b.typeText(t, "Error paths first.")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "goal port: steering note n1", false)
	if s, _ := os.ReadFile(filepath.Join(b.root, "goals/port/steering.md")); !strings.Contains(string(s), "Error paths first.") {
		t.Errorf("steering.md:\n%s", s)
	}

	b.keys(t, "b")
	if b.mode != modeGoalBudget || b.answer.Value() != "100" {
		t.Fatalf("b: mode %v value %q", b.mode, b.answer.Value())
	}
	b.answer.SetValue("")
	b.typeText(t, "lots")
	b.keys(t, "ctrl+s")
	if b.mode != modeGoalBudget || !strings.Contains(b.screen(), "invalid budget") {
		t.Fatalf("bad budget not refused:\n%s", b.screen())
	}
	b.answer.SetValue("")
	b.typeText(t, "$250")
	b.keys(t, "ctrl+s")
	b.wantNotice(t, "goal port: budget $250", false)
	if g := b.goalStatus(t, "port"); g.Budget.Total != 250 {
		t.Errorf("budget %v", g.Budget.Total)
	}

	b.keys(t, "p")
	if g := b.goalStatus(t, "port"); g.Status != goal.Held || g.Hold != goal.HoldPaused {
		t.Fatalf("p: %s %s", g.Status, g.Hold)
	}
	b.reload(t)
	b.keys(t, "p")
	if g := b.goalStatus(t, "port"); g.Status != goal.Active {
		t.Fatalf("p again: %s", g.Status)
	}

	b.reload(t)
	b.pickGoal(t, "fin")
	b.keys(t, "a")
	if b.mode != modeConfirm || b.goalStatus(t, "fin").Status != goal.Confirm {
		t.Fatalf("a didn't ask first: mode %v", b.mode)
	}
	b.keys(t, "y")
	if g := b.goalStatus(t, "fin"); g.Status != goal.Done {
		t.Errorf("a y: %s", g.Status)
	}

	b.reload(t)
	b.pickGoal(t, "fin2")
	b.keys(t, "r")
	if b.mode != modeGoalReopen {
		t.Fatalf("r: mode %v", b.mode)
	}
	b.typeText(t, "the CLI flags are missing")
	b.keys(t, "ctrl+s")
	if g := b.goalStatus(t, "fin2"); g.Status != goal.Active {
		t.Errorf("r: %s", g.Status)
	}
	if s, _ := os.ReadFile(filepath.Join(b.root, "goals/fin2/steering.md")); !strings.Contains(string(s), "the CLI flags are missing") {
		t.Errorf("reopen note not in steering.md:\n%s", s)
	}

	// A key that doesn't apply says why.
	b.reload(t)
	b.pickGoal(t, "stop")
	b.keys(t, "a")
	b.wantNotice(t, "only a goal the director proposes done is accepted", true)
}

// A read-only board refuses the keys that change a goal, and still pages a transcript.
func TestGoalKeysReadOnly(t *testing.T) {
	b, paged := goalKeysBoard(t, Options{ReadOnly: true})
	b.pickGoal(t, "port")
	for _, k := range []string{"n", "p", "b"} {
		b.keys(t, k)
		b.wantNotice(t, k+": read-only board", true)
	}
	if g := b.goalStatus(t, "port"); g.Status != goal.Active || b.mode != modeBoard {
		t.Errorf("read-only: %s, mode %v", g.Status, b.mode)
	}
	b.keys(t, "l")
	if len(*paged) != 1 {
		t.Errorf("l on a read-only board paged %d", len(*paged))
	}
}

// l pages the selected tick's transcript; c forks its session in a tab labelled with the goal,
// logging the fork's start note so its cost counts.
func TestGoalTranscriptAndFork(t *testing.T) {
	b, paged := goalKeysBoard(t, Options{})
	b.pickGoal(t, "port")
	b.keys(t, "l")
	if len(*paged) != 1 || !strings.HasPrefix((*paged)[0], "goal port tick 3\n") || !strings.Contains((*paged)[0], "> tick 3: go") {
		t.Fatalf("paged %q", *paged)
	}

	b.keys(t, "c")
	var fork hc.RunParams
	for _, c := range b.core.CallsTo("terminal.run") {
		if p := c.(hc.RunParams); p.Labels[hc.LabelRole] == hc.RoleFork {
			fork = p
		}
	}
	if fork.Labels[hc.LabelGoal] != "port" || fork.Labels[hc.LabelTick] != "3" || !slices.Contains(fork.Argv, "--fork-session") {
		t.Fatalf("fork %+v; notice %q", fork, b.notice)
	}
	evs, err := events.Read(b.root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evs, func(e events.Event) bool {
		return e.Ticket == goal.EventKey("port") && strings.HasPrefix(e.Detail, "director fork of tick 3 ")
	}) {
		t.Errorf("no fork start note in %+v", evs)
	}

	// A goal with no ticks has nothing to page or fork.
	b.pickGoal(t, "stop")
	b.keys(t, "l")
	b.wantNotice(t, "has no tick with a session", true)
}

// J filters the job list to the goal's jobs, named on a line of its own, until esc; job cards
// carry a muted goal tag.
func TestGoalJobsFilter(t *testing.T) {
	b, _ := goalKeysBoard(t, Options{})
	b.keys(t, "esc")
	b.showDrafts = true
	b.fixSelection()
	if s := b.screen(); !strings.Contains(s, "◎ port") {
		t.Errorf("no goal tag on job 00002's card:\n%s", s)
	}
	b.keys(t, "g", "g")
	b.pickGoal(t, "port")
	b.keys(t, "J")
	if b.goalsOpen || b.goalFilter != "port" {
		t.Fatalf("J: goals open %v, filter %q", b.goalsOpen, b.goalFilter)
	}
	s := b.screen()
	if !strings.Contains(s, "◎ goal port · its jobs only · esc clears") || !strings.Contains(s, "Lexer") || strings.Contains(s, "00001") {
		t.Errorf("J:\n%s", s)
	}
	b.keys(t, "esc")
	if b.goalFilter != "" || !strings.Contains(b.screen(), "00001") {
		t.Errorf("esc kept the goal filter %q", b.goalFilter)
	}
}

// s shows a running tick's screen at the foot of the Goals view's pane, and refuses a goal with
// no running tick.
func TestGoalTickScreen(t *testing.T) {
	m, fake := goalBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 45})
	openGoalsView(t, m)
	send(t, m, key("j"), key("s"))
	if m.showScreen || !strings.Contains(m.notice, "no running tick") {
		t.Errorf("s with no running tick: %v %q", m.showScreen, m.notice)
	}
	term, err := fake.Run(t.Context(), hc.RunParams{Labels: map[string]string{hc.LabelProject: "rotor", hc.LabelRole: hc.RoleDirector}})
	if err != nil {
		t.Fatal(err)
	}
	_ = fake.SetStatus(term.Address, &hc.Status{State: hc.StatusWorking})
	_ = fake.SetScreen(term.Address, "director at work\n")
	stream := fake.Subscribe(t.Context(), hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, m, stream)
	m.files.Goals[1].Tick = &director.TickRecord{N: 14, Started: now.Add(-time.Minute), Terminal: term.Address, Session: "s-14"}
	if hints := m.goalHints(m.selectedGoal()); !slices.Contains(hints, "s screen") {
		t.Errorf("hints %v", hints)
	}
	send(t, m, key("s"))
	s := ansi.Strip(m.Render())
	if !m.showScreen || !strings.Contains(s, "─ tick 14 screen") || !strings.Contains(s, "director at work") {
		t.Errorf("s:\n%s", s)
	}
}
