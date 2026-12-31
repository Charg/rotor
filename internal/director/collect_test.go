package director_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/limit"
)

// collectEnv is tickEnv with a known session cost and no real transcripts.
func collectEnv(t *testing.T) (director.Ticker, *hctest.Fake) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	tk, core, _ := tickEnv(t)
	tk.Cost = func(string) (float64, error) { return 1.25, nil }
	return tk, core
}

// startTick starts a tick of port with triggers and returns its record.
func startTick(t *testing.T, tk director.Ticker, a director.Action) director.TickRecord {
	t.Helper()
	if a.Goal == "" {
		a = director.Action{Kind: director.Tick, Goal: "port", Triggers: []director.Trigger{{Kind: director.JobDone, Job: "00101"}}}
	}
	if _, err := tk.Start(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	rec, _, err := director.ReadTick(tk.D.Config.Data, "port")
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// endTurn plays the tick's agent: it works, writes result (none when ""), and goes idle.
func endTurn(t *testing.T, tk director.Ticker, core *hctest.Fake, rec director.TickRecord, result string) {
	t.Helper()
	if result != "" {
		path := director.ResultPath(tk.D.Config.Data, "port", rec.N)
		if err := os.WriteFile(path, []byte(result), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.SetStatus(rec.Terminal, &hc.Status{State: hc.StatusWorking}); err != nil {
		t.Fatal(err)
	}
	if err := core.SetStatus(rec.Terminal, &hc.Status{State: hc.StatusIdle}); err != nil {
		t.Fatal(err)
	}
}

func logTick(t *testing.T, data string, n int, evs ...events.Event) {
	t.Helper()
	for _, e := range evs {
		e.Goal, e.Tick = "port", n
		if err := events.Append(data, e); err != nil {
			t.Fatal(err)
		}
	}
}

func lastOf(t *testing.T, tk director.Ticker, core *hctest.Fake) director.LastTick {
	t.Helper()
	rec, _, err := director.ReadTick(tk.D.Config.Data, "port")
	if err != nil {
		t.Fatal(err)
	}
	term, err := core.Get(t.Context(), rec.Terminal)
	return rec.Last(term, err == nil, time.Now())
}

// A usable result: the tick is done, its notes seen, its log written with the actions, the one the
// log has and the result doesn't list, cost and measures, and its terminal closed. Collecting again
// changes nothing.
func TestCollectUsable(t *testing.T) {
	tk, core := collectEnv(t)
	data := tk.D.Config.Data
	if err := goal.AppendMeasure(data, "port", goal.Point{TS: time.Now().Add(-time.Hour), Head: "a", Passing: 3, Total: 10}); err != nil {
		t.Fatal(err)
	}
	rec := startTick(t, tk, director.Action{})
	if got := lastOf(t, tk, core).State; got != director.TickRunning {
		t.Fatalf("before its turn ends the tick is %s, want running", got)
	}
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "" {
		t.Fatalf("collect of a running tick = %q, %v", detail, err)
	}
	logTick(t, data, rec.N,
		events.Event{Ticket: "00120", To: "draft", Detail: "created (feature)"},
		events.Event{Ticket: "00120", From: "draft", To: "ready"},
		events.Event{Ticket: "00001/03", To: "draft", Detail: "concern raised by director"})
	endTurn(t, tk, core, rec, `{"summary":"split the parser job\nmore","phase":"parser",
"notes":[{"id":"n1","response":"done"},{"id":"n2","response":"noted"}],
"actions":[{"command":"job new","job":"00120","reason":"split"},{"command":"job ready","job":"00120","reason":"queue low"}]}`)
	if got := lastOf(t, tk, core).State; got != director.TickEnded {
		t.Fatalf("after its turn the tick is %s, want ended", got)
	}
	detail, err := tk.Collect(t.Context(), "port")
	if err != nil {
		t.Fatal(err)
	}
	if want := "tick 1 done: split the parser job (1 action(s) not in its result)"; detail != want {
		t.Errorf("detail = %q, want %q", detail, want)
	}
	got, _, _ := director.ReadTick(data, "port")
	if got.State != director.TickDone || got.NotesSeen != 2 || got.Ended.IsZero() {
		t.Errorf("record = %+v", got)
	}
	b, err := os.ReadFile(director.TickLogPath(data, "port", 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"state": "done"`, `"cost": 1.25`, `"phase": "parser"`, `"reason": "queue low"`,
		`"unreported": [`, `"command": "concern"`, `"response": "noted"`, `"measure_before"`, `"session": "`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("tick log lacks %s:\n%s", want, b)
		}
	}
	if _, err := core.Get(t.Context(), rec.Terminal); err == nil {
		t.Error("the collected tick's terminal is still open")
	}
	info, _ := os.Stat(director.TickLogPath(data, "port", 1))
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "" {
		t.Errorf("collecting again = %q, %v", detail, err)
	}
	if again, _ := os.Stat(director.TickLogPath(data, "port", 1)); !again.ModTime().Equal(info.ModTime()) {
		t.Error("collecting again rewrote the tick log")
	}
}

// An unusable result fails the tick; the plan retries it once with the same triggers, and a second
// unusable result holds the goal.
func TestCollectUnusableRetryThenHold(t *testing.T) {
	tk, core := collectEnv(t)
	data := tk.D.Config.Data
	rec := startTick(t, tk, director.Action{})
	endTurn(t, tk, core, rec, `{"idle":"nothing to do"}`)
	detail, err := tk.Collect(t.Context(), "port")
	if err != nil || detail != "tick 1 unusable: result has no summary" {
		t.Fatalf("collect = %q, %v", detail, err)
	}
	last := lastOf(t, tk, core)
	f := director.Facts{Slug: "port", Goal: goal.Frontmatter{Status: goal.Active}, Last: last, Now: time.Now()}
	d := director.PlanGoal(f)
	if len(d.Actions) != 1 || d.Actions[0].Kind != director.Tick || !d.Actions[0].Retry || len(d.Actions[0].Triggers) != 1 {
		t.Fatalf("plan after a failed tick = %+v, want one retry with its triggers", d.Actions)
	}
	retry := startTick(t, tk, d.Actions[0])
	if retry.N != 2 || !retry.Retry || retry.Problem != "result has no summary" || !retry.Since.Equal(rec.Since) || retry.Triggers[0].Job != "00101" {
		t.Errorf("retry record = %+v", retry)
	}
	endTurn(t, tk, core, retry, "")
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "tick 2 unusable: no result written" {
		t.Fatalf("collect of the retry = %q, %v", detail, err)
	}
	f.Last = lastOf(t, tk, core)
	d = director.PlanGoal(f)
	if len(d.Actions) != 1 || d.Actions[0].Kind != director.Hold || d.Actions[0].Hold != goal.HoldTickFailed {
		t.Errorf("plan after a failed retry = %+v, want a tick-failed hold", d.Actions)
	}
	if _, err := os.Stat(director.TickLogPath(data, "port", 2)); err != nil {
		t.Error(err)
	}
}

// A tick whose turn ended with no result while the account hold holds is left as it is: it reads
// as running (limit's resume tells it to carry on), no retry is spent and nothing is closed. Once it
// is resumed and ends its turn with a result, it is collected.
func TestCollectRefusedWaits(t *testing.T) {
	tk, core := collectEnv(t)
	data := tk.D.Config.Data
	rec := startTick(t, tk, director.Action{})
	transcript(t, rec.Session, limitRefusal)
	endTurn(t, tk, core, rec, "")
	detail, err := tk.Collect(t.Context(), "port")
	if err != nil || !strings.Contains(detail, "account hold") {
		t.Fatalf("collect = %q, %v", detail, err)
	}
	if s, err := limit.Read(data); err != nil || len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != rec.Terminal {
		t.Fatalf("hold = %+v, %v; want the tick interrupted", s, err)
	}
	if got := lastOf(t, tk, core); got.State != director.TickRunning {
		t.Errorf("a refused tick reads %s, want running", got.State)
	}
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "" {
		t.Errorf("collecting the waiting tick again = %q, %v", detail, err)
	}
	if _, err := core.Get(t.Context(), rec.Terminal); err != nil {
		t.Errorf("the refused tick was closed: %v", err)
	}
	if _, err := os.Stat(director.TickLogPath(data, "port", 1)); err == nil {
		t.Error("a waiting tick got a log")
	}
	// Resumed after the hold: it finishes with a result.
	endTurn(t, tk, core, rec, `{"summary":"carried on","idle":"waiting on grading","notes":[{"id":"n1","response":"ok"},{"id":"n2","response":"ok"}]}`)
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "tick 1 done: carried on" {
		t.Errorf("collect after the resume = %q, %v", detail, err)
	}
}

// A tick that ended without a result on a turn of its own while another agent's hold is up isn't
// interrupted (nothing will tell it to carry on): it is left uncollected, and once the hold lifts
// the next collect judges it, with nobody resuming it by hand.
func TestCollectForeignHold(t *testing.T) {
	tk, core := collectEnv(t)
	data := tk.D.Config.Data
	rec := startTick(t, tk, director.Action{})
	if _, err := limit.Raise(data, cost.Refused{Kind: cost.RefusalLimit, Text: "limit"}, limit.Agent{Terminal: "t9", Role: "worker"},
		limit.Backoff{Limit: time.Hour}, time.Now()); err != nil {
		t.Fatal(err)
	}
	endTurn(t, tk, core, rec, "")
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || detail != "" {
		t.Fatalf("collect under another agent's hold = %q, %v; want it left", detail, err)
	}
	if s, _ := limit.Read(data); len(s.Interrupted) != 1 || s.Interrupted[0].Terminal != "t9" {
		t.Errorf("interrupted = %+v, want only t9", s.Interrupted)
	}
	if after, _, _ := director.ReadTick(data, "port"); after.Turn != rec.Turn || after.State != "" {
		t.Errorf("record = %+v, want it untouched", after)
	}
	if _, err := limit.Clear(data); err != nil {
		t.Fatal(err)
	}
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || !strings.HasPrefix(detail, "tick 1 unusable") {
		t.Fatalf("collect after the hold lifted = %q, %v", detail, err)
	}
	last := lastOf(t, tk, core)
	d := director.PlanGoal(director.Facts{Slug: "port", Goal: goal.Frontmatter{Status: goal.Active}, Last: last, Now: time.Now()})
	if last.State != director.TickFailed || len(d.Actions) != 1 || !d.Actions[0].Retry {
		t.Errorf("last %s, plan %+v: want the tick retried", last.State, d.Actions)
	}
}

// A tick whose session is gone without a result while the hold holds is refused: the plan ticks
// again with the same triggers, no retry spent.
func TestCollectRefusedExited(t *testing.T) {
	tk, core := collectEnv(t)
	rec := startTick(t, tk, director.Action{})
	if _, err := limit.Raise(tk.D.Config.Data, cost.Refused{Kind: cost.RefusalLimit, Text: "limit"}, limit.Agent{Terminal: "t9", Role: "worker"},
		limit.Backoff{Limit: time.Hour}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := core.Finish(rec.Terminal, 1); err != nil {
		t.Fatal(err)
	}
	if detail, err := tk.Collect(t.Context(), "port"); err != nil || !strings.Contains(detail, "refused") {
		t.Fatalf("collect = %q, %v", detail, err)
	}
	last := lastOf(t, tk, core)
	d := director.PlanGoal(director.Facts{Slug: "port", Goal: goal.Frontmatter{Status: goal.Active}, Last: last, Now: time.Now()})
	if last.State != director.TickRefused || len(d.Actions) != 1 || d.Actions[0].Kind != director.Tick || d.Actions[0].Retry {
		t.Errorf("last %s, plan %+v: want a fresh tick with the same triggers", last.State, d.Actions)
	}
}

// A result naming a checkpoint holds the goal there.
func TestCollectCheckpoint(t *testing.T) {
	tk, core := collectEnv(t)
	data := tk.D.Config.Data
	rec := startTick(t, tk, director.Action{})
	endTurn(t, tk, core, rec, `{"summary":"parser ported","idle":"checkpoint","checkpoint":"parser done",
"notes":[{"id":"n1","response":"ok"},{"id":"n2","response":"ok"}]}`)
	if _, err := tk.Collect(t.Context(), "port"); err != nil {
		t.Fatal(err)
	}
	g, err := goal.Load(data, "port")
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != goal.Held || g.Hold != goal.HoldCheckpoint {
		t.Errorf("goal = %s/%s, want held at the checkpoint", g.Status, g.Hold)
	}
}

// limitRefusal is the last entry of a session Claude Code refused on the account's five-hour
// limit (see internal/cost/testdata).
const limitRefusal = `{"type":"assistant","timestamp":"2026-12-01T10:00:10.000Z","message":{"model":"<synthetic>","role":"assistant",` +
	`"content":[{"type":"text","text":"You've hit your session limit · resets 2am (America/New_York)"}]},"error":"rate_limit",` +
	`"isApiErrorMessage":true,"quotaLimits":{"status":"rejected","rateLimitType":"five_hour"}}` + "\n"

// transcript writes session's transcript under the test's Claude Code config directory.
func transcript(t *testing.T, session, body string) {
	t.Helper()
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-wt", session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
