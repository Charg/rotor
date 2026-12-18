package tui

import (
	"fmt"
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
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// parseGoal parses goal slug's goal.md from its frontmatter lines and title.
func parseGoal(t *testing.T, slug, title, fm string) *goal.Goal {
	t.Helper()
	dir := "/repo/goals/" + slug
	g, err := goal.Parse(slug, dir, dir+"/goal.md", []byte("---\n"+fm+"---\n# "+title+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// goalBoard is a board of two goals sharing 4 workers with ad-hoc jobs (weights 2, 1 and 1):
// port-to-go active, measured, with collected ticks and jobs in several statuses; docs-site held
// for its budget. Its core has the jobs' workers.
func goalBoard(t *testing.T) (*Model, *hctest.Fake) {
	t.Helper()
	fake := hctest.New()
	port := parseGoal(t, "port-to-go", "Rewrite X from Python to Go",
		"status: active\nmeasure: {command: just measure}\ndone_when: passing == total\nbudget: {total: 350, warn: 0.8}\nweight: 2\n")
	docs := parseGoal(t, "docs-site", "Move the docs to the new site",
		"status: held\nhold: budget\nmeasure: {command: just docs-check}\ndone_when: passing == total\nbudget: {total: 100}\n")
	var pts []goal.Point
	for i, p := range []float64{40, 44, 47, 52, 55, 58, 61, 62} {
		pts = append(pts, goal.Point{TS: now.Add(-time.Duration(9-i) * time.Hour), Passing: p, Total: 120})
	}
	pts = append(pts[:3], append([]goal.Point{{TS: now.Add(-6 * time.Hour), Err: "timed out"}}, pts[3:]...)...)
	ticks := []director.TickLog{
		{N: 13, State: director.TickDone, Started: now.Add(-2 * time.Hour), Ended: now.Add(-2*time.Hour + 4*time.Minute),
			Triggers: []director.Trigger{{Kind: "job-done", Job: "00118", At: now.Add(-2 * time.Hour)}},
			Session:  "4f1c2d3e-0000-4000-8000-000000000001", Cost: 1.84, Phase: "parser",
			Summary: "split 00117's leftovers into 00122, 00123; queue 2",
			Actions: []director.Did{
				{Command: "job new", Job: "00122", Reason: "00117's error paths are their own job"},
				{Command: "job new", Job: "00123", Reason: "the CLI flags need the parser first"},
				{Command: "job relate", Job: "00123", Reason: "blocked by 00122"},
				{Command: "job ready", Job: "00122", Reason: "queue below depth 2"},
			},
			Unreported:    []director.Logged{{Command: "job edit", Job: "00123"}},
			MeasureBefore: &goal.Point{Passing: 61, Total: 120}, MeasureAfter: &goal.Point{Passing: 62, Total: 120}},
		{N: 12, State: director.TickDone, Started: now.Add(-3 * time.Hour), Phase: "parser",
			Triggers: []director.Trigger{{Kind: "measure"}}, Summary: "readied 00121; note n3 acknowledged"},
		{N: 11, State: director.TickFailed, Started: now.Add(-5 * time.Hour),
			Triggers: []director.Trigger{{Kind: "job-failed", Job: "00117"}}, Problem: "no result written"},
	}
	f := files()
	f.Jobs = map[int]*job.Job{}
	add := func(serial int, slug, title, status, goalSlug string) {
		f.Jobs[serial] = spec(t, serial, slug, title, "status: "+status+"\ngoal: "+goalSlug+"\n")
		f.Since[ticket.JobID(serial)] = now.Add(-20 * time.Minute)
	}
	add(117, "errors", "Error paths", "superseded", "port-to-go")
	add(118, "lexer", "Lexer", "done", "port-to-go")
	add(121, "parser", "Parser", "in-progress", "port-to-go")
	add(122, "parse-errors", "Parse errors", "grading", "port-to-go")
	add(123, "flags", "CLI flags", "ready", "port-to-go")
	add(124, "ast-dump", "AST dump", "draft", "port-to-go")
	add(130, "nav", "Docs navigation", "failed", "docs-site")
	add(140, "adhoc", "An ad-hoc job", "in-progress", "")
	f.Events = []events.Event{
		{TS: now.Add(-30 * time.Minute), Ticket: goal.EventKey("docs-site"), From: "active", To: "held", Actor: "rotor", Detail: "spent $101 of $100"},
	}
	f.Goals = []GoalInfo{
		{Goal: docs, Spend: 101.2, Measures: []goal.Point{{TS: now.Add(-time.Hour), Passing: 8, Total: 10}}},
		{Goal: port, Spend: 111.4, Measures: pts, Ticks: ticks,
			Tick: &director.TickRecord{N: 13, State: director.TickDone, Started: now.Add(-2 * time.Hour)}},
	}
	f.Decision = &reconcile.Record{Goals: []reconcile.Wait{
		{Kind: reconcile.WaitTick, Goal: "port-to-go", Until: now.Add(3 * time.Minute), Reason: "tick settling: job-done"},
	}}
	m := newModel(fake, Options{Config: config.Config{MaxWorkers: 4, AdhocWeight: 1}})
	send(t, m, FilesMsg{Files: f}, CoreMsg{Event: hc.Event{Kind: hc.EventSnapshot}})
	return m, fake
}

// openGoalsView presses g g on m.
func openGoalsView(t *testing.T, m *Model) {
	t.Helper()
	send(t, m, key("g"), key("g"))
	if !m.goalsOpen {
		t.Fatal("g g didn't open the Goals view")
	}
}

// g g opens the Goals view: goal cards (measure bar, spend against budget, worker share, director
// state) with the held goal under Needs you, and the selected goal's detail pane (phase, measure
// sparkline and bar, spend with its marks, workers, jobs by status). esc goes back to the board.
func TestGoldenGoals(t *testing.T) {
	m, _ := goalBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 30})
	before := m.sel
	openGoalsView(t, m)
	if m.goalSel != "docs-site" {
		t.Errorf("cursor on %q, want the goal under Needs you first", m.goalSel)
	}
	send(t, m, key("j"))
	if m.goalSel != "port-to-go" {
		t.Errorf("j: cursor on %q", m.goalSel)
	}
	out := m.Render()
	checkSize(t, out, 150, 30)
	golden(t, "goals", out)
	if m.selectedJob() != nil {
		t.Error("a job is selected in the Goals view")
	}
	send(t, m, key("x"))
	if m.mode != modeBoard || m.noticeErr {
		t.Errorf("x in the Goals view acted on a job: mode %v, notice %q", m.mode, m.notice)
	}
	send(t, m, key("esc"))
	if m.goalsOpen || m.sel != before {
		t.Errorf("esc: goals open %v, sel %v (want %v)", m.goalsOpen, m.sel, before)
	}
	// g g toggles it, and narrow it stacks the pane under the list.
	openGoalsView(t, m)
	send(t, m, key("g"), key("g"))
	if m.goalsOpen {
		t.Error("g g in the Goals view didn't close it")
	}
	send(t, m, tea.WindowSizeMsg{Width: 80, Height: 40})
	openGoalsView(t, m)
	out = m.Render()
	checkSize(t, out, 80, 40)
	golden(t, "goals_narrow", out)
}

// A held goal, a goal the director proposes done and one past its budget warning are callouts at
// the top of the attention list's Needs you; a click on one opens the Goals view on it.
func TestGoldenGoalCallout(t *testing.T) {
	m, _ := goalBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 150, Height: 30})
	out := m.Render()
	checkSize(t, out, 150, 30)
	golden(t, "goal_callout", out)
	s := m.sections()
	if s[0].title != "Needs you" || len(s[0].goals) != 1 || s[0].goals[0].Goal.Slug != "docs-site" {
		t.Fatalf("Needs you goals: %+v", s[0])
	}
	x, y := at(t, m, "docs-site  Move the docs", 0)
	click(t, m, x, y)
	if !m.goalsOpen || m.goalSel != "docs-site" {
		t.Errorf("click: goals open %v on %q", m.goalsOpen, m.goalSel)
	}

	for name, tc := range map[string]struct {
		fm    string
		spend float64
		want  string
	}{
		"confirm": {"status: confirm\ndone_when: all done\nbudget: {total: 100}\n", 10, "the director proposes done: all ported"},
		"warn":    {"status: active\ndone_when: all done\nbudget: {total: 100, warn: 0.5}\n", 60, "budget warning: spent $60 of $100 (60%)"},
		"fine":    {"status: active\ndone_when: all done\nbudget: {total: 100, warn: 0.5}\n", 40, ""},
		"paused":  {"status: held\nhold: paused\ndone_when: all done\nbudget: {total: 100}\n", 0, "held: paused"},
	} {
		g := &GoalInfo{Goal: parseGoal(t, "g", "G", tc.fm), Spend: tc.spend}
		m.files.Events = append(m.files.Events, events.Event{Ticket: goal.EventKey("g"), From: "active", To: "confirm", Detail: "all ported"})
		c, ok := m.goalCallout(g)
		if ok != (tc.want != "") || !strings.HasPrefix(c.text, tc.want) {
			t.Errorf("%s: callout %v %q, want %q", name, ok, c.text, tc.want)
		}
	}
}

// The header counts the open goals with their spend against their budgets, after the drafts; it
// drops them before the inbox, and a click opens the Goals view.
func TestGoldenHeaderGoals(t *testing.T) {
	m, _ := goalBoard(t)
	send(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	h := ansi.Strip(m.header(120))
	if !strings.HasPrefix(h, "2 goals · $213/$450") {
		t.Errorf("header %q", h)
	}
	var out []string
	for _, w := range []int{120, 40, 20} {
		out = append(out, m.header(w))
	}
	golden(t, "header_goals", strings.Join(out, "\n"))
	click(t, m, 2, 0)
	if !m.goalsOpen {
		t.Error("a click on the goals part didn't open the Goals view")
	}
	if dropGoals <= dropInbox {
		t.Errorf("goals drop at %d, the inbox at %d: the goals must go first", dropGoals, dropInbox)
	}
}

// The bars keep the pane's width under hex themes, where styles wrap every cell.
func TestGoalsWidthHexThemes(t *testing.T) {
	for _, th := range []Theme{themeCatppuccin, themeDracula} {
		for _, w := range []int{150, 110, 80} {
			t.Run(fmt.Sprintf("%s/%d", th.Name, w), func(t *testing.T) {
				m, _ := goalBoard(t)
				useTheme(t, th)
				send(t, m, tea.WindowSizeMsg{Width: w, Height: 30})
				openGoalsView(t, m)
				send(t, m, key("j"))
				checkSize(t, m.Render(), w, 30)
				for _, g := range m.goals() {
					for i, l := range m.goalCard(g, 40) {
						if n := ansi.StringWidth(l); n != 40 {
							t.Errorf("%s card line %d is %d cells: %q", g.Goal.Slug, i, n, ansi.Strip(l))
						}
					}
				}
				for _, l := range []string{m.spendLine(m.selectedGoal(), 70), m.measureLine(m.selectedGoal(), 70)} {
					if n := ansi.StringWidth(l); n > 70 {
						t.Errorf("line is %d cells, want at most 70: %q", n, ansi.Strip(l))
					}
				}
			})
		}
	}
}

// The sparkline scales a passing/total measure on 0..1 and a bare number between its extremes,
// skipping err points; the spend bar marks the warning and the budget.
func TestGoalBars(t *testing.T) {
	pts := []goal.Point{{Passing: 0, Total: 10}, {Err: "x"}, {Passing: 5, Total: 10}, {Passing: 10, Total: 10}}
	if got := sparkline(pts); got != "▁▅█" {
		t.Errorf("sparkline %q", got)
	}
	if got := sparkline([]goal.Point{{Passing: 3}, {Passing: 5}, {Passing: 4}}); got != "▁█▅" {
		t.Errorf("bare sparkline %q", got)
	}
	if got := ansi.Strip(spendBar(0.3, 0.8, 10, stDim)); got != "███·····│·│" {
		t.Errorf("spend bar %q", got)
	}
	if got := ansi.Strip(spendBar(1.4, 0.8, 10, stDim)); got != "████████│█│" {
		t.Errorf("spend bar over budget %q", got)
	}
}

// LoadFiles reads each goal with its measure history, tick record and collected ticks, newest
// first; a draft goal's spend isn't read.
func TestLoadGoals(t *testing.T) {
	data := t.TempDir()
	testutil.WriteFile(t, data, "goals/port/goal.md", "---\nstatus: active\ndone_when: passing == total\nbudget: {total: 10}\n---\n# Port it\n")
	testutil.WriteFile(t, data, "goals/later/goal.md", "---\nstatus: draft\ndone_when: x\nbudget: {total: 5}\n---\n# Later\n")
	testutil.WriteFile(t, data, "state/director/port/measure.jsonl", "{\"ts\":\"2026-01-02T10:00:00Z\",\"passing\":3,\"total\":9}\n")
	testutil.WriteFile(t, data, "state/director/port/tick.json", "{\"n\":2,\"triggers\":[],\"since\":\"2026-01-02T10:00:00Z\",\"started\":\"2026-01-02T10:00:00Z\",\"state\":\"done\"}\n")
	testutil.WriteFile(t, data, "state/director/port/ticks/0001.json", "{\"n\":1,\"state\":\"done\",\"summary\":\"first\"}\n")
	testutil.WriteFile(t, data, "state/director/port/ticks/0002.json", "{\"n\":2,\"state\":\"failed\",\"problem\":\"no result\"}\n")
	f, err := LoadFiles(data)
	if err != nil || f.Err != nil {
		t.Fatal(err, f.Err)
	}
	if len(f.Goals) != 2 || f.Goals[0].Goal.Slug != "later" || f.Goals[1].Goal.Slug != "port" {
		t.Fatalf("goals %+v", f.Goals)
	}
	p := f.Goals[1]
	if len(p.Measures) != 1 || p.Measures[0].Passing != 3 || p.Tick == nil || p.Tick.N != 2 ||
		len(p.Ticks) != 2 || p.Ticks[0].N != 2 || p.Ticks[1].Summary != "first" {
		t.Errorf("port: %+v", p)
	}
}
