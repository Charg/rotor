package director_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
)

var update = flag.Bool("update", false, "rewrite the tick prompt goldens")

// TestTickPromptGoldens pins a tick's first prompt to testdata. Regenerate with
// go test ./internal/director -update.
func TestTickPromptGoldens(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	base := func() director.TickPromptData {
		return director.TickPromptData{Goal: "port", Tick: 4, GoalPath: "/d/goals/port/goal.md", NotesPath: "/d/goals/port/notes.md",
			ResultPath: "/d/state/director/port/results/0004.json",
			Triggers:   []director.Trigger{{Kind: director.JobDone, Job: "00101", At: at}, {Kind: director.QueueLow, At: at}}}
	}
	first := base()
	first.Tick, first.Triggers = 1, []director.Trigger{{Kind: director.Started, At: at}, {Kind: director.QueueLow, At: at}}
	steered := base()
	steered.Steering = []director.Note{{ID: "n2", N: 2, Text: "Leave the CLI alone for now."}, {ID: "n3", N: 3, Text: "Prefer small jobs."}}
	retry := base()
	retry.Retry, retry.Problem = true, "result has no summary"
	for name, d := range map[string]director.TickPromptData{"first": first, "triggers": base(), "steered": steered, "retry": retry} {
		t.Run(name, func(t *testing.T) {
			got, err := director.RenderTickPrompt(d)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", "tick-prompt-"+name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("prompt differs from %s (go test ./internal/director -update):\n%s", path, got)
			}
		})
	}
}

func tickEnv(t *testing.T) (director.Ticker, *hctest.Fake, string) {
	t.Helper()
	root := testutil.GitRepo(t)
	cfg := config.Default(root)
	cfg.Data = t.TempDir()
	cfg.Project = "proj"
	testutil.WriteFile(t, cfg.Data, "goals/port/goal.md", "---\nstatus: active\ndone_when: x\nmodel: opus\n---\n# port - Port\n")
	testutil.WriteFile(t, cfg.Data, "goals/port/steering.md", "# Steering notes for port\n\n## n1 2026-12-01T10:00:00Z\n\nFirst.\n\n## n2 2026-12-01T11:00:00Z\n\nSecond,\non two lines.\n")
	core := hctest.New()
	core.After("terminal.run", func(c hctest.Call) {
		rp := c.Params.(hc.RunParams)
		terms, err := core.List(context.Background(), hc.ListParams{Labels: rp.Labels})
		if err != nil || len(terms) == 0 {
			panic(fmt.Sprint("director not found: ", err))
		}
		if err := core.SetStatus(terms[len(terms)-1].Address, &hc.Status{State: hc.StatusIdle}); err != nil {
			panic(err)
		}
	})
	return director.Ticker{D: &dispatch.Dispatcher{Config: cfg, Core: core, Poll: time.Millisecond}}, core, root
}

func TestSteeringNotes(t *testing.T) {
	tk, _, _ := tickEnv(t)
	g, err := goal.Load(tk.D.Config.Data, "port")
	if err != nil {
		t.Fatal(err)
	}
	notes, err := director.SteeringNotes(g)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 2 || notes[0].ID != "n1" || notes[0].Text != "First." || notes[1].N != 2 || notes[1].Text != "Second,\non two lines." ||
		!notes[1].At.Equal(time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("notes = %+v", notes)
	}
}

// A tick starts one terminal: the director's command with a session and goal.md's model, in the
// main checkout, labelled and with its env, its record written with the terminal and the notes to
// acknowledge. While it runs no second starts, even from a fresh Ticker (a restart); once it is
// collected the next tick closes it and gets the next number.
func TestTickStart(t *testing.T) {
	tk, core, root := tickEnv(t)
	data := tk.D.Config.Data
	a := director.Action{Kind: director.Tick, Goal: "port", Triggers: []director.Trigger{{Kind: director.Started}}}
	note, err := tk.Start(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok, err := director.ReadTick(data, "port")
	if err != nil || !ok {
		t.Fatalf("record: %v %v", ok, err)
	}
	if rec.N != 1 || rec.Terminal == "" || rec.Session == "" || len(rec.Notes) != 2 || rec.State != "" || len(rec.Triggers) != 1 {
		t.Errorf("record = %+v", rec)
	}
	if want := director.StartNote(1, rec.Terminal, rec.Session); note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	term, err := core.Get(t.Context(), rec.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if term.Label(hc.LabelRole) != hc.RoleDirector || term.Label(hc.LabelGoal) != "port" || term.Label(hc.LabelTick) != "1" || term.Job() != "" || term.Judges() {
		t.Errorf("labels = %v", term.Labels)
	}
	if got, want := strings.Join(term.Argv, " "), "claude --session-id "+rec.Session+" --model opus"; got != want || term.Cwd != root {
		t.Errorf("runs %q in %s, want %q in %s", got, term.Cwd, want, root)
	}
	runs := core.CallsTo("terminal.run")
	env := runs[len(runs)-1].(hc.RunParams).Env
	for k, v := range map[string]string{"ROTOR_ROLE": "director", "ROTOR_GOAL": "port", "ROTOR_TICK": "1", "ROTOR_PROJECT": "proj",
		"ROTOR_RESULT": director.ResultPath(data, "port", 1), "ROTOR_JOBS": filepath.Join(data, "jobs")} {
		if env[k] != v {
			t.Errorf("env %s = %q, want %q", k, env[k], v)
		}
	}
	if n := countDirectors(t, core); n != 1 {
		t.Errorf("%d director terminals, want 1", n)
	}

	restarted := director.Ticker{D: tk.D}
	if _, err := restarted.Start(t.Context(), a); !errors.Is(err, director.ErrTicking) {
		t.Errorf("second start beside a live tick = %v, want ErrTicking", err)
	}
	if n := countDirectors(t, core); n != 1 {
		t.Errorf("%d director terminals after a second start, want 1", n)
	}
	if got, _, _ := director.ReadTick(data, "port"); got.Terminal != rec.Terminal {
		t.Errorf("the refused start changed the record: %+v", got)
	}

	// Collected (ticket 03 does this), its notes acknowledged: the next tick gets n 2 and no notes.
	if err := core.Finish(rec.Terminal, 0); err != nil {
		t.Fatal(err)
	}
	rec.State, rec.NotesSeen, rec.Notes = director.TickDone, 2, nil
	writeJSONFile(t, director.TickPath(data, "port"), rec)
	if err := events.Append(data, events.Event{Ticket: goal.EventKey("port"), Detail: note}); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Start(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	next, _, _ := director.ReadTick(data, "port")
	if next.N != 2 || len(next.Notes) != 0 || next.NotesSeen != 2 || next.Terminal == rec.Terminal {
		t.Errorf("next record = %+v", next)
	}
	if _, err := core.Get(t.Context(), rec.Terminal); err == nil {
		t.Error("the finished tick's terminal wasn't closed")
	}
}

// A tick that can't start leaves the record it found.
func TestTickStartFailureRestores(t *testing.T) {
	tk, _, _ := tickEnv(t)
	tk.D.Config.Planner.Command, tk.D.Config.Mgmt.Command = nil, nil
	prev := director.TickRecord{N: 3, State: director.TickDone, NotesSeen: 1}
	writeJSONFile(t, director.TickPath(tk.D.Config.Data, "port"), prev)
	if _, err := tk.Start(t.Context(), director.Action{Kind: director.Tick, Goal: "port"}); err == nil {
		t.Fatal("start without a command succeeded")
	}
	if got, _, _ := director.ReadTick(tk.D.Config.Data, "port"); got.N != 3 || got.State != director.TickDone {
		t.Errorf("record after a failed start = %+v, want the old one", got)
	}
}

// A held goal doesn't tick.
func TestTickStartHeld(t *testing.T) {
	tk, core, _ := tickEnv(t)
	testutil.WriteFile(t, tk.D.Config.Data, "goals/port/goal.md", "---\nstatus: held\nhold: paused\ndone_when: x\n---\n# port - Port\n")
	if _, err := tk.Start(t.Context(), director.Action{Kind: director.Tick, Goal: "port"}); err == nil {
		t.Error("a held goal ticked")
	}
	if n := countDirectors(t, core); n != 0 {
		t.Errorf("%d director terminals, want none", n)
	}
}

func countDirectors(t *testing.T, core *hctest.Fake) int {
	t.Helper()
	ts, err := core.List(t.Context(), hc.ListParams{All: true, Labels: map[string]string{hc.LabelRole: hc.RoleDirector}})
	if err != nil {
		t.Fatal(err)
	}
	return len(ts)
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
