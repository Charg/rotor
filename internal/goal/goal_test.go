package goal_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

var actors = []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor, ticket.Director}

type move struct {
	from, to goal.Status
	actor    ticket.Actor
}

// allowed is every move the state machine allows, spelled out.
var allowed = []move{
	{goal.Draft, goal.Active, ticket.Human},
	{goal.Active, goal.Held, ticket.Rotor},
	{goal.Active, goal.Held, ticket.Human},
	{goal.Active, goal.Held, ticket.Director},
	{goal.Held, goal.Active, ticket.Human},
	{goal.Active, goal.Confirm, ticket.Director},
	{goal.Active, goal.Done, ticket.Director},
	{goal.Confirm, goal.Done, ticket.Human},
	{goal.Confirm, goal.Active, ticket.Human},
	{goal.Draft, goal.Abandoned, ticket.Human},
	{goal.Active, goal.Abandoned, ticket.Human},
	{goal.Held, goal.Abandoned, ticket.Human},
	{goal.Confirm, goal.Abandoned, ticket.Human},
}

func TestCheckMatchesTable(t *testing.T) {
	ok := map[move]bool{}
	for _, m := range allowed {
		ok[m] = true
	}
	for _, from := range goal.Statuses {
		for _, to := range goal.Statuses {
			for _, actor := range actors {
				err := goal.Check(from, to, actor)
				m := move{from, to, actor}
				var te *goal.TransitionError
				switch {
				case ok[m] && err != nil:
					t.Errorf("%v: want allowed, got %v", m, err)
				case !ok[m] && !errors.As(err, &te):
					t.Errorf("%v: want TransitionError, got %v", m, err)
				}
			}
		}
	}
	if err := goal.Check(goal.Draft, goal.Active, ticket.Director); err == nil ||
		err.Error() != "draft → active is for human, not director" {
		t.Errorf("Check(draft, active, director) = %v", err)
	}
}

// Every status is reachable from draft, and done and abandoned are final.
func TestRulesShape(t *testing.T) {
	reach := map[goal.Status]bool{goal.Draft: true}
	for changed := true; changed; {
		changed = false
		for _, r := range goal.Rules {
			if reach[r.From] && !reach[r.To] {
				reach[r.To], changed = true, true
			}
		}
	}
	for _, s := range goal.Statuses {
		if !reach[s] {
			t.Errorf("%s is unreachable from draft", s)
		}
	}
	for _, r := range goal.Rules {
		if r.From.Final() {
			t.Errorf("%s → %s: %s is final", r.From, r.To, r.From)
		}
		if r.Guard == "" {
			t.Errorf("%s → %s has no guard text", r.From, r.To)
		}
	}
	if !goal.Done.Final() || !goal.Abandoned.Final() || goal.Held.Final() {
		t.Error("Final is wrong")
	}
}

// writeGoal writes goal slug with status, done_when and extra frontmatter lines.
func writeGoal(t *testing.T, data, slug string, status goal.Status, doneWhen, extra string) {
	t.Helper()
	path := goal.Path(data, slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nstatus: " + string(status) + " # state\ndone_when: \"" + doneWhen +
		"\"\nbudget:\n  total: 100 # dollars\n  warn: 0.8\n" + extra + "---\n\n# g - Goal\n\nBody.\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// guardFor is what a move needs beyond the actor, so every allowed move can be made.
func guardFor(m move) (hold goal.Hold, extra string) {
	switch {
	case m.to == goal.Held && m.actor == ticket.Human:
		hold = goal.HoldPaused
	case m.to == goal.Held && m.actor == ticket.Director:
		hold = goal.HoldCheckpoint
	case m.to == goal.Held:
		hold = goal.HoldBudget
	case m.from == goal.Active && m.to == goal.Done:
		extra = "done: director\n"
	}
	return hold, extra
}

func TestTransitionEveryAllowedMove(t *testing.T) {
	for _, m := range allowed {
		t.Run(string(m.from)+"-"+string(m.to)+"-"+string(m.actor), func(t *testing.T) {
			data := t.TempDir()
			hold, extra := guardFor(m)
			writeGoal(t, data, "g", m.from, "it works", extra)
			g, ev, err := goal.Transition(data, goal.Request{Slug: "g", To: m.to, Actor: m.actor, Hold: hold, Detail: "why"})
			if err != nil {
				t.Fatal(err)
			}
			if g.Status != m.to || g.Hold != hold {
				t.Errorf("goal = %s hold %q", g.Status, g.Hold)
			}
			back, err := goal.Load(data, "g")
			if err != nil {
				t.Fatal(err)
			}
			if back.Status != m.to || back.Hold != hold {
				t.Errorf("on disk: %s hold %q", back.Status, back.Hold)
			}
			b, _ := os.ReadFile(goal.Path(data, "g"))
			if !strings.Contains(string(b), "status: "+string(m.to)+" # state") || !strings.Contains(string(b), "total: 100 # dollars") {
				t.Errorf("comments lost:\n%s", b)
			}
			evs, err := events.Read(data)
			if err != nil {
				t.Fatal(err)
			}
			if len(evs) != 1 || evs[0] != ev {
				t.Fatalf("events = %+v, want just %+v", evs, ev)
			}
			want := "why"
			if hold != "" {
				want = "hold: " + string(hold) + "; why"
			}
			if ev.Ticket != "goal:g" || ev.Ticket != goal.EventKey("g") || ev.From != string(m.from) || ev.To != string(m.to) ||
				ev.Actor != string(m.actor) || ev.Detail != want {
				t.Errorf("event = %+v", ev)
			}
		})
	}
}

func TestTransitionRefused(t *testing.T) {
	measure := "measure:\n  command: just measure\n"
	for _, tc := range []struct {
		name     string
		from     goal.Status
		doneWhen string
		extra    string
		points   []string
		req      goal.Request
		want     string
	}{
		{"wrong actor", goal.Draft, "x", "", nil, goal.Request{To: goal.Active, Actor: ticket.Director}, "is for human, not director"},
		{"final", goal.Done, "x", "", nil, goal.Request{To: goal.Active, Actor: ticket.Human}, "cannot move from done to active"},
		{"abandoned final", goal.Abandoned, "x", "", nil, goal.Request{To: goal.Draft, Actor: ticket.Human}, "cannot move"},
		{"from mismatch", goal.Active, "x", "", nil, goal.Request{From: goal.Held, To: goal.Active, Actor: ticket.Human}, "is active, not held"},
		{"start without done_when", goal.Draft, "", "", nil, goal.Request{To: goal.Active, Actor: ticket.Human}, "done_when is empty"},
		{"hold without reason", goal.Active, "x", "", nil, goal.Request{To: goal.Held, Actor: ticket.Rotor}, "needs a reason"},
		{"person holds for budget", goal.Active, "x", "", nil, goal.Request{To: goal.Held, Actor: ticket.Human, Hold: goal.HoldBudget}, "only as paused"},
		{"director pauses", goal.Active, "x", "", nil, goal.Request{To: goal.Held, Actor: ticket.Director, Hold: goal.HoldPaused}, "only at a checkpoint"},
		{"hold on another move", goal.Draft, "x", "", nil, goal.Request{To: goal.Active, Actor: ticket.Human, Hold: goal.HoldPaused}, "only for a move to held"},
		{"done but confirm mode", goal.Active, "x", "", nil, goal.Request{To: goal.Done, Actor: ticket.Director}, "propose done (confirm)"},
		{"confirm but director mode", goal.Active, "x", "done: director\n", nil, goal.Request{To: goal.Confirm, Actor: ticket.Director}, "the director closes it"},
		{"measure with no point", goal.Active, "passing == total", "done: director\n" + measure, nil,
			goal.Request{To: goal.Done, Actor: ticket.Director}, "no measure point yet"},
		{"confirm with measure unmet", goal.Active, "passing == total", measure, []string{"{\"passing\":3,\"total\":4}"},
			goal.Request{To: goal.Confirm, Actor: ticket.Director}, "the last measure (3/4) doesn't meet done_when"},
		{"accept with measure unmet", goal.Confirm, "passing == total", measure, []string{"{\"passing\":3,\"total\":4}"},
			goal.Request{To: goal.Done, Actor: ticket.Human}, "doesn't meet done_when"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := t.TempDir()
			writeGoal(t, data, "g", tc.from, tc.doneWhen, tc.extra)
			if tc.points != nil {
				writeMeasure(t, data, "g", tc.points...)
			}
			before, _ := os.ReadFile(goal.Path(data, "g"))
			tc.req.Slug = "g"
			_, _, err := goal.Transition(data, tc.req)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			after, _ := os.ReadFile(goal.Path(data, "g"))
			if string(before) != string(after) {
				t.Error("refused transition wrote goal.md")
			}
			if evs, _ := events.Read(data); len(evs) != 0 {
				t.Errorf("refused transition logged %v", evs)
			}
		})
	}
}

func writeMeasure(t *testing.T, data, slug string, lines ...string) {
	t.Helper()
	path := goal.MeasureFile(data, slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// With a measure the director closes the goal only once the last usable point meets done_when;
// a later failed run doesn't count.
func TestTransitionMeasureMet(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "g", goal.Active, "passing >= 0.9 * total", "done: director\nmeasure:\n  command: just measure\n  timeout: 15m\n")
	writeMeasure(t, data, "g", "{\"passing\":9,\"total\":10}", "{\"err\":\"timed out\"}")
	g, _, err := goal.Transition(data, goal.Request{Slug: "g", To: goal.Done, Actor: ticket.Director})
	if err != nil {
		t.Fatal(err)
	}
	if g.Measure == nil || g.Measure.Timeout != 15*time.Minute {
		t.Errorf("measure = %+v", g.Measure)
	}
}

func TestLeavingHeldClearsHold(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "g", goal.Active, "x", "")
	if _, _, err := goal.Transition(data, goal.Request{Slug: "g", To: goal.Held, Actor: ticket.Human, Hold: goal.HoldPaused}); err != nil {
		t.Fatal(err)
	}
	g, _, err := goal.Transition(data, goal.Request{Slug: "g", To: goal.Active, Actor: ticket.Human})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(goal.Path(data, "g"))
	if g.Hold != "" || strings.Contains(string(b), "hold:") {
		t.Errorf("hold kept: %q\n%s", g.Hold, b)
	}
}

func TestUpdateBudget(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "g", goal.Held, "x", "hold: budget\n")
	_, ev, err := goal.Update(data, "g", ticket.Human, "budget 100 → 250.5", func(g *goal.Goal) error {
		g.SetBudgetTotal(250.5)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ev.From != "held" || ev.To != "held" || ev.Ticket != "goal:g" {
		t.Errorf("event = %+v", ev)
	}
	g, err := goal.Load(data, "g")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(goal.Path(data, "g"))
	if g.Budget.Total != 250.5 || g.Budget.Warn != 0.8 || !strings.Contains(string(b), "total: 250.5 # dollars") {
		t.Errorf("budget = %+v\n%s", g.Budget, b)
	}
	writeGoal(t, data, "d", goal.Done, "x", "")
	if _, _, err := goal.Update(data, "d", ticket.Human, "", nil); err == nil {
		t.Error("updated a done goal")
	}
}

// A budget the goal.md lacks is added as a block mapping.
func TestSetBudgetTotalNew(t *testing.T) {
	data := t.TempDir()
	path := goal.Path(data, "g")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte("---\nstatus: draft\n---\n# g\n"), 0o644)
	if _, _, err := goal.Update(data, "g", ticket.Human, "", func(g *goal.Goal) error { g.SetBudgetTotal(40); return nil }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if want := "---\nstatus: draft\nbudget:\n  total: 40\n---\n# g\n"; string(b) != want {
		t.Errorf("goal.md = %q, want %q", b, want)
	}
}

func TestCreateAndList(t *testing.T) {
	data := t.TempDir()
	g, err := goal.Create(data, "parser", "Port the parser")
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != goal.Draft || g.DoneMode() != goal.DoneConfirm || g.Title() != "parser - Port the parser" || g.Budget.Warn != 0.8 {
		t.Errorf("created = %+v, title %q", g.Frontmatter, g.Title())
	}
	if _, err := goal.Create(data, "parser", ""); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second create: %v", err)
	}
	if _, err := goal.Create(data, "Bad Slug", ""); err == nil {
		t.Error("created a goal with a bad slug")
	}
	writeGoal(t, data, "alpha", goal.Active, "x", "")
	_ = os.MkdirAll(goal.Dir(data, "broken"), 0o755)
	_ = os.WriteFile(goal.Path(data, "broken"), []byte("---\nstatus: nope\n---\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(data, "goals", ".hidden"), 0o755)
	goals, problems, err := goal.List(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 2 || goals[0].Slug != "alpha" || goals[1].Slug != "parser" {
		t.Errorf("goals = %v", goals)
	}
	if len(problems) != 1 || !strings.Contains(problems[0].Error(), "status \"nope\"") {
		t.Errorf("problems = %v", problems)
	}
	if !goal.Exists(data, "alpha") || goal.Exists(data, "missing") {
		t.Error("Exists is wrong")
	}
	if _, err := goal.Load(data, "missing"); err == nil || !strings.Contains(err.Error(), "no goal missing") {
		t.Errorf("Load(missing) = %v", err)
	}
}

func TestParseRefuses(t *testing.T) {
	for _, fm := range []string{"status: draft\nhold: nap\n", "status: draft\ndone: maybe\n", "status: draft\nbudget: {total: -1}\n", "status: \n"} {
		if _, err := goal.Parse("g", "", "", []byte("---\n"+fm+"---\n")); err == nil {
			t.Errorf("parsed %q", fm)
		}
	}
}

func TestAppendNote(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "g", goal.Active, "x", "")
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	for i, want := range []string{"n1", "n2"} {
		id, err := goal.AppendNote(data, "g", " note "+want+"\n", now.Add(time.Duration(i)*time.Minute))
		if err != nil || id != want {
			t.Fatalf("AppendNote = %q, %v; want %s", id, err, want)
		}
	}
	b, _ := os.ReadFile(filepath.Join(goal.Dir(data, "g"), goal.SteeringFile))
	want := "# Steering notes for g\n\n## n1 2026-12-17T10:00:00Z\n\nnote n1\n\n## n2 2026-12-17T10:01:00Z\n\nnote n2\n"
	if string(b) != want {
		t.Errorf("steering.md = %q, want %q", b, want)
	}
	if _, err := goal.AppendNote(data, "g", "  ", now); err == nil {
		t.Error("appended an empty note")
	}
	writeGoal(t, data, "d", goal.Abandoned, "x", "")
	if _, err := goal.AppendNote(data, "d", "late", now); err == nil {
		t.Error("noted an abandoned goal")
	}
}

func TestMet(t *testing.T) {
	p := goal.Point{Passing: 95, Total: 100}
	for expr, want := range map[string]bool{
		"passing == total":         false,
		"passing >= 0.95 * total":  true,
		"passing > 0.95*total":     false,
		"passing != total":         true,
		"total <= 100":             true,
		"passing < 90":             false,
		"2 * passing >= total * 1": true,
	} {
		got, err := goal.Met(expr, p)
		if err != nil || got != want {
			t.Errorf("Met(%q) = %v, %v; want %v", expr, got, err, want)
		}
	}
	for _, bad := range []string{"all tests pass", "passing == ", "passing >= tests"} {
		if _, err := goal.Met(bad, p); err == nil {
			t.Errorf("Met(%q) passed", bad)
		}
	}
}

// Goal events are keyed goal:<slug>, which the job event readers skip.
func TestGoalEventsIgnoredByJobReaders(t *testing.T) {
	data := t.TempDir()
	writeGoal(t, data, "g", goal.Draft, "x", "")
	_, ev, err := goal.Transition(data, goal.Request{Slug: "g", To: goal.Active, Actor: ticket.Human, Detail: "worker t1, session s1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := job.ParseSerial(ev.Ticket); err == nil {
		t.Errorf("job.ParseSerial(%q) parsed", ev.Ticket)
	}
	if _, err := ticket.ParseID(ev.Ticket); err == nil {
		t.Errorf("ticket.ParseID(%q) parsed", ev.Ticket)
	}
	evs := []events.Event{
		ev,
		{Ticket: "00007", From: "ready", To: "in-progress", Detail: "worker t1, session w1"},
	}
	refs := cost.Refs(evs, 7)
	if len(refs) != 1 {
		t.Errorf("cost.Refs = %+v, want only job 00007's", refs)
	}
	if job.Dispatched(evs[:1], 0) {
		t.Error("a goal event counted as a dispatch")
	}
}
