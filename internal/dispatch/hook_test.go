package dispatch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// A fresh dispatch runs setup in the new worktree, with the hook environment, before the
// worker's terminal starts.
func TestDispatchRunsSetup(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Setup = []string{
		"touch ran-$ROTOR_JOB",
		`printf '%s\n' "$ROTOR_ROOT" "$ROTOR_WORKTREE" "$ROTOR_BRANCH" "$PWD" > env.txt`,
	}
	plan := e.plan(t)
	ranFirst := false
	e.onWorkerRun(func(term hc.Terminal) {
		_, err := os.Stat(filepath.Join(plan.Worktree, "ran-00001"))
		ranFirst = err == nil
		if tab := term.Label(app.LabelTab); tab != "" {
			e.must(e.app.AddTerminal(tab, term.Address))
		}
		e.must(e.core.SetStatus(term.Address, trustPrompt))
	})
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if !ranFirst {
		t.Error("setup's marker wasn't there when the worker's terminal started")
	}
	b, err := os.ReadFile(filepath.Join(plan.Worktree, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pwd, _ := filepath.EvalSymlinks(plan.Worktree)
	want := strings.Join([]string{e.root, plan.Worktree, plan.Branch, pwd}, "\n") + "\n"
	if string(b) != want {
		t.Errorf("setup saw\n%s\nwant\n%s", b, want)
	}
}

// A redispatch into the dead worker's worktree doesn't run setup again.
func TestRedispatchSkipsSetup(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Setup = []string{"echo ran >> setup.log"}
	deadWorker(t, e)
	res, err := e.d.RedispatchJob(t.Context(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(res.Worktree, "setup.log")); string(b) != "ran\n" {
		t.Errorf("setup.log = %q, want setup run once", b)
	}
}

// A failing setup fails dispatch at step setup and undoes it, naming the command.
func TestDispatchSetupFails(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Setup = []string{"echo installing", "echo oops >&2; false"}
	_, err := e.d.DispatchJob(t.Context(), 1)
	var se *dispatch.StepError
	if !errors.As(err, &se) || se.Step != "setup" || se.Undo != nil {
		t.Fatalf("err = %#v, want a StepError at setup with a clean undo", err)
	}
	if msg := err.Error(); !strings.Contains(msg, `"echo oops >&2; false"`) || !strings.Contains(msg, "oops") {
		t.Errorf("err = %q, want the failing command and its output", msg)
	}
	e.assertClean(t)
	if s := e.job(t).Status; s != ticket.Ready {
		t.Errorf("job %s, want ready", s)
	}
	if terms := e.core.CallsTo("terminal.run"); len(terms) != 0 {
		t.Errorf("a terminal started after setup failed: %v", terms)
	}
}

// workerExits makes the worker exit as it boots, failing dispatch after setup.
func workerExits(e *env) {
	e.onWorkerRun(func(term hc.Terminal) {
		if tab := term.Label(app.LabelTab); tab != "" {
			e.must(e.app.AddTerminal(tab, term.Address))
		}
		e.must(e.core.Finish(term.Address, 1))
	})
}

// Once setup has started, undoing the dispatch runs teardown while the worktree is still there.
func TestDispatchUndoRunsTeardown(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup []string
		fail  func(*env)
		step  string
	}{
		{"setup fails partway", []string{"true", "false"}, func(*env) {}, "setup"},
		{"boot fails", []string{"true"}, workerExits, "boot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			marker := filepath.Join(t.TempDir(), "torn")
			e.d.Config.Setup = tc.setup
			e.d.Config.Teardown = []string{`test -e "$ROTOR_WORKTREE/.git" && echo "$ROTOR_JOB" > ` + marker}
			tc.fail(e)
			_, err := e.d.DispatchJob(t.Context(), 1)
			var se *dispatch.StepError
			if !errors.As(err, &se) || se.Step != tc.step || se.Undo != nil {
				t.Fatalf("err = %#v, want a StepError at %s with a clean undo", err, tc.step)
			}
			if b, err := os.ReadFile(marker); err != nil || string(b) != "00001\n" {
				t.Errorf("teardown marker = %q, %v; want teardown run in the worktree before it went", b, err)
			}
			e.assertClean(t)
		})
	}
}

// A failing teardown doesn't keep the worktree, and shows in Undo.
func TestDispatchUndoTeardownFails(t *testing.T) {
	e := newEnv(t)
	e.d.Config.Setup = []string{"true"}
	e.d.Config.Teardown = []string{"false"}
	workerExits(e)
	_, err := e.d.DispatchJob(t.Context(), 1)
	var se *dispatch.StepError
	if !errors.As(err, &se) || se.Step != "boot" || se.Undo == nil || !strings.Contains(se.Undo.Error(), `teardown failed: "false"`) {
		t.Fatalf("err = %#v, want a StepError at boot whose Undo names the teardown", err)
	}
	e.assertClean(t)
}

// Teardown alone, with no setup, doesn't run when a dispatch is undone: setup never started.
func TestDispatchUndoWithoutSetupSkipsTeardown(t *testing.T) {
	e := newEnv(t)
	marker := filepath.Join(t.TempDir(), "torn")
	e.d.Config.Teardown = []string{"touch " + marker}
	workerExits(e)
	if _, err := e.d.DispatchJob(t.Context(), 1); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("teardown ran without setup (%v)", err)
	}
	e.assertClean(t)
}
