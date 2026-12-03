package dispatch_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var (
	feat1 = ticket.FeatureID(1)
	id04  = ticket.ID{Feature: 1, Number: 4}
)

const ticketFmt = `---
title: %s
status: %s
blocked_by: [%s]
touches: []
---

# body
`

func writeTicket(t *testing.T, root, file, title, status, blockedBy string) {
	t.Helper()
	content := strings.NewReplacer("%s", "\x00").Replace(ticketFmt)
	for _, v := range []string{title, status, blockedBy} {
		content = strings.Replace(content, "\x00", v, 1)
	}
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/"+file, content)
}

// env is a project with feature 00001 ready (ticket 01 done, 02 ready and blocked by 04, 04 ready
// and blocked by 01), a fake core and a fake app with the project's space open.
type env struct {
	root  string
	core  *hctest.Fake
	app   *apptest.Fake
	space string
	d     *dispatch.Dispatcher
}

var trustPrompt = &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission, Msg: "trust this folder", App: "claude-code"}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := testutil.GitRepo(t)
	writeTicket(t, root, "01-base.md", "Base", "done", "")
	writeTicket(t, root, "02-wire-up.md", "Wire up", "ready", `"04"`)
	writeTicket(t, root, "04-dispatch-reap.md", "Dispatch and reap", "ready", `"01"`)
	testutil.WriteFile(t, root, ".scratch/rotor-00001/spec.md", "---\nstatus: ready\n---\n# rotor-00001 - The feature\n")

	cfg := config.Default(root)
	cfg.Project = "proj"
	cfg.Verify = []string{"just lint", "just test"}
	cfg.Worker.Command = []string{"claude", "--model", "haiku"}

	e := &env{root: root, core: hctest.New(), app: apptest.New()}
	created, err := e.app.NewSpace(t.Context(), app.NewSpace{Name: "proj", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	e.space = created.Space
	testutil.WriteFile(t, root, ".rotor/app.json", `{"space_id": "`+e.space+`"}`)
	// Terminals the app starts run in the core, as in herdr.
	e.app.NewTerminal = func(folder string, _ []string) string {
		term, err := e.core.Run(context.Background(), hc.RunParams{Cwd: folder})
		if err != nil {
			return "app-only" // a scripted terminal.run failure: the core never has it
		}
		return term.Address
	}
	// A well-behaved worker: the app shows it in its tab, Claude Code asks to trust the folder, and
	// goes idle once trusted.
	e.onWorkerRun(func(term hc.Terminal) {
		if tab := term.Label(app.LabelTab); tab != "" {
			if err := e.app.AddTerminal(tab, term.Address); err != nil {
				panic(err)
			}
		}
		e.must(e.core.SetStatus(term.Address, trustPrompt))
	})
	e.core.After("terminal.keys", func(c hctest.Call) {
		e.must(e.core.SetStatus(c.Params.(hctest.KeysCall).Terminal, &hc.Status{State: hc.StatusIdle, App: "claude-code"}))
	})
	e.d = &dispatch.Dispatcher{
		Config: cfg, Core: e.core, App: e.app, Poll: time.Millisecond, BootTimeout: 2 * time.Second,
		ShowTimeout: 200 * time.Millisecond,
	}
	return e
}

func (e *env) must(err error) {
	if err != nil {
		panic(err)
	}
}

// onWorkerRun runs fn after the worker's terminal.run (not the app's own terminals).
func (e *env) onWorkerRun(fn func(hc.Terminal)) {
	e.core.After("terminal.run", func(c hctest.Call) {
		p := c.Params.(hc.RunParams)
		if p.Name == "" {
			return
		}
		term, err := e.core.Get(context.Background(), p.Name)
		e.must(err)
		fn(term)
	})
}

func (e *env) ticket(t *testing.T) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Find(e.root, id04)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (e *env) feature(t *testing.T) *feature.Feature {
	t.Helper()
	f, err := feature.Find(e.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (e *env) plan(t *testing.T) dispatch.Plan {
	return dispatch.FeaturePlanFor(e.d.Config, e.feature(t))
}

func (e *env) runCall(t *testing.T) hc.RunParams {
	t.Helper()
	for _, c := range e.core.CallsTo("terminal.run") {
		if p := c.(hc.RunParams); p.Name != "" {
			return p
		}
	}
	t.Fatal("worker never run")
	return hc.RunParams{}
}

func (e *env) keys() [][]string {
	var out [][]string
	for _, c := range e.core.CallsTo("terminal.keys") {
		out = append(out, c.(hctest.KeysCall).Keys)
	}
	return out
}

func (e *env) lastSend(t *testing.T) string {
	t.Helper()
	sends := e.core.CallsTo("terminal.send")
	if len(sends) == 0 {
		t.Fatal("no prompt sent")
	}
	return sends[len(sends)-1].(hc.SendParams).Text
}

// assertClean checks nothing dispatch made is left: no worktree, branch, tab, terminal or record.
func (e *env) assertClean(t *testing.T) {
	t.Helper()
	plan := e.plan(t)
	if _, err := os.Stat(plan.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree %s left behind (%v)", plan.Worktree, err)
	}
	if out := testutil.Git(t, e.root, "worktree", "list", "--porcelain"); strings.Count(out, "worktree ") != 1 {
		t.Errorf("worktrees left behind:\n%s", out)
	}
	if ok, _ := (gitx.Git{}).BranchExists(t.Context(), e.root, plan.Branch); ok {
		t.Errorf("branch %s left behind", plan.Branch)
	}
	s, ok := e.app.Layout().Space(e.space)
	if !ok || len(s.Tabs) != 1 {
		t.Errorf("tabs left behind: %+v", e.app.Layout())
	}
	if terms, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(terms) != 0 {
		t.Errorf("terminals left behind: %+v", terms)
	}
	if _, err := os.Stat(dispatch.RecordPath(e.root, feat1)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worker record left behind (%v)", err)
	}
}

// The worker's terminal, tab, settings and boot: what TestDispatchFeature leaves to the launch.
func TestDispatchLaunch(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.plan(t)
	if res.Terminal == "" || res.Space != e.space || res.TabID == "" || res.Headless != "" {
		t.Fatalf("result = %+v, want a worker in a tab of space %s", res, e.space)
	}
	rec, err := dispatch.LoadRecord(e.root, feat1)
	if err != nil || rec != (dispatch.Record{Terminal: res.Terminal, Space: res.Space, Tab: res.TabID}) {
		t.Errorf("record = %+v, %v; result %+v", rec, err, res)
	}

	settingsPath := filepath.Join(plan.Worktree, dispatch.SettingsFile)
	b, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var settings dispatch.Settings
	if err := json.Unmarshal(b, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Permissions.DefaultMode != "auto" {
		t.Errorf("settings = %s", b)
	}

	run := e.runCall(t)
	wantArgv := []string{"claude", "--model", "haiku", "--settings", settingsPath}
	if !slices.Equal(run.Argv, wantArgv) || run.Cwd != plan.Worktree || run.Name != plan.Name {
		t.Errorf("run = %+v", run)
	}
	for k, want := range map[string]string{app.LabelSpace: e.space, app.LabelTab: res.TabID} {
		if run.Labels[k] != want {
			t.Errorf("label %s = %q, want %q (labels %v)", k, run.Labels[k], want, run.Labels)
		}
	}
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT"} {
		if got, ok := run.Env[k]; !ok || got != "" {
			t.Errorf("env %s = %q (set %v), want blanked", k, got, ok)
		}
	}

	// Trust prompt answered with exactly down, enter; prompt sent once, only if idle.
	if got := e.keys(); len(got) != 1 || !slices.Equal(got[0], []string{"down", "enter"}) {
		t.Errorf("keys = %v", got)
	}
	sends := e.core.CallsTo("terminal.send")
	if len(sends) != 1 {
		t.Fatalf("sends = %v", sends)
	}
	if send := sends[0].(hc.SendParams); send.If != "idle" || send.Terminal != res.Terminal {
		t.Errorf("send = %+v", send)
	}

	// The tab shows only the worker: the app's own terminal is gone.
	if _, tab, ok := e.app.Layout().Tab(res.TabID); !ok || tab.Name != "f-00001" {
		t.Fatalf("tab %s: %+v", res.TabID, e.app.Layout())
	}
	if terms, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(terms) != 1 || terms[0].Address != res.Terminal {
		t.Errorf("core terminals = %+v", terms)
	}
}

func TestDispatchHeadless(t *testing.T) {
	for name, setup := range map[string]func(*env){
		"no app":            func(e *env) { e.d.App = nil },
		"app unavailable":   func(e *env) { e.app.SetUnavailable(true) },
		"no space recorded": func(e *env) { e.must(os.Remove(filepath.Join(e.root, ".rotor/app.json"))) },
		"space not in app":  func(e *env) { testutil.WriteFile(t, e.root, ".rotor/app.json", `{"space_id":"gone"}`) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			res, err := e.d.DispatchFeature(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if res.Headless == "" || res.TabID != "" {
				t.Errorf("result = %+v, want headless", res)
			}
			run := e.runCall(t)
			if _, ok := run.Labels[app.LabelSpace]; ok {
				t.Errorf("headless worker labelled into the app: %v", run.Labels)
			}
			if slices.ContainsFunc(e.app.Calls(), func(c apptest.Call) bool { return c.Command == "tab.new" }) {
				t.Error("tab.new called headless")
			}
			if s := e.feature(t).Status; s != ticket.InProgress {
				t.Errorf("feature %s", s)
			}
		})
	}
}

func TestDispatchFailureUndoes(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name    string
		setup   func(*testing.T, *env)
		wantErr string
		noKeys  bool
	}{
		{"bad prompt override", func(_ *testing.T, e *env) { e.d.Config.Worker.Prompt = "missing.md" }, "prompt", false},
		{"terminal.run fails", func(_ *testing.T, e *env) {
			e.core.Fail("terminal.run", hctest.ErrorKind("terminal.run", hc.KindSpawnFailed, "no such program"))
		}, "run:", false},
		{"app never shows the worker", func(_ *testing.T, e *env) {
			e.onWorkerRun(func(term hc.Terminal) { e.must(e.core.SetStatus(term.Address, trustPrompt)) })
		}, "never showed", false},
		{"other permission prompt", func(_ *testing.T, e *env) {
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
				e.must(e.core.SetStatus(term.Address, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission, Msg: "run rm -rf /"}))
			})
		}, "blocked (permission): run rm -rf /", true},
		{"question", func(_ *testing.T, e *env) {
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
				e.must(e.core.SetStatus(term.Address, &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedQuestion, Msg: "trust this folder?"}))
			})
		}, "blocked (question): trust this folder?", true},
		{"worker exits", func(_ *testing.T, e *env) {
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
				e.must(e.core.Finish(term.Address, 1))
			})
		}, "exited 1", true},
		{"never reports", func(_ *testing.T, e *env) {
			e.d.BootTimeout = 50 * time.Millisecond
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
			})
		}, "never came up idle (last booting)", true},
		{"deadline lands right before a status read", func(_ *testing.T, e *env) {
			// The boot timeout passes between a poll and the next read: the read fails with the
			// bare deadline, and the error still says what the worker was last seen doing.
			e.d.BootTimeout = 50 * time.Millisecond
			e.d.Core = &lateGet{API: e.core}
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
			})
		}, "never came up idle (last booting)", true},
		{"trust keys fail", func(_ *testing.T, e *env) { e.core.Fail("terminal.keys", boom) }, "folder-trust prompt: boom", false},
		{"send refused", func(_ *testing.T, e *env) {
			e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
		}, "send:", false},
		{"feature changed meanwhile", func(t *testing.T, e *env) {
			e.core.After("terminal.send", func(hctest.Call) {
				if _, _, err := feature.Transition(e.root, feature.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
					t.Error(err)
				}
			})
		}, "not ready", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(t, e)
			_, err := e.d.DispatchFeature(t.Context(), 1)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			var se *dispatch.StepError
			if !errors.As(err, &se) || se.Undo != nil {
				t.Fatalf("err = %#v, want a StepError with a clean undo", err)
			}
			e.assertClean(t)
			if tt.noKeys && len(e.keys()) != 0 {
				t.Errorf("keys sent to a prompt rotor must not answer: %v", e.keys())
			}
			if tt.name != "feature changed meanwhile" && e.feature(t).Status != ticket.Ready {
				t.Errorf("feature %s, want ready", e.feature(t).Status)
			}
		})
	}
}

// A dispatch cancelled midway (rotor quitting) still undoes everything it made: the rollback runs
// on a context of its own, so no exited terminal is left labelled for the feature.
func TestDispatchCancelledUndoes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shown bool // the app shows the worker before the cancel
	}{
		{"while the app is yet to show the worker", false},
		{"while the worker boots", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx, cancel := context.WithCancel(t.Context())
			e.d.ShowTimeout, e.d.BootTimeout = 10*time.Second, 10*time.Second
			e.onWorkerRun(func(term hc.Terminal) {
				if tab := term.Label(app.LabelTab); tab != "" && tc.shown {
					e.must(e.app.AddTerminal(tab, term.Address))
				}
				// Booting, never idle: only the cancel ends the wait.
				time.AfterFunc(20*time.Millisecond, cancel)
			})
			_, err := e.d.DispatchFeature(ctx, 1)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the cancellation", err)
			}
			var se *dispatch.StepError
			if !errors.As(err, &se) || se.Undo != nil {
				t.Fatalf("err = %#v, want a StepError with a clean undo", err)
			}
			e.assertClean(t)
			if s := e.feature(t).Status; s != ticket.Ready {
				t.Errorf("feature %s, want ready", s)
			}
		})
	}
}

func TestDispatchKeepsExistingBranch(t *testing.T) {
	e := newEnv(t)
	plan := e.plan(t)
	testutil.Git(t, e.root, "branch", plan.Branch)
	e.core.Fail("terminal.send", errors.New("boom"))
	if _, err := e.d.DispatchFeature(t.Context(), 1); err == nil {
		t.Fatal("want error")
	}
	if ok, _ := (gitx.Git{}).BranchExists(t.Context(), e.root, plan.Branch); !ok {
		t.Error("rollback deleted a branch dispatch didn't create")
	}
	if _, err := os.Stat(plan.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree left behind: %v", err)
	}
}

// A core terminal already holding the worker's name fails the start before any prompt goes out.
func TestDispatchNameTaken(t *testing.T) {
	e := newEnv(t)
	if _, err := e.core.Run(t.Context(), hc.RunParams{Name: "proj-00001"}); err != nil {
		t.Fatal(err)
	}
	_, err := e.d.DispatchFeature(t.Context(), 1)
	if err == nil || !strings.Contains(err.Error(), "name_taken") {
		t.Fatalf("err = %v, want name_taken", err)
	}
	if e.feature(t).Status == ticket.InProgress {
		t.Error("feature moved")
	}
	if len(e.core.Sent("proj-00001")) != 0 {
		t.Error("prompt sent")
	}
}

func TestReap(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Reap(t.Context(), 1, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("reap of an in-progress feature without force: %v", err)
	}
	if _, err := os.Stat(res.Worktree); err != nil {
		t.Fatalf("refused reap touched the worktree: %v", err)
	}

	got, err := e.d.Reap(t.Context(), 1, true)
	if err != nil {
		t.Fatal(err)
	}
	want := dispatch.ReapResult{Terminals: []string{res.Terminal}, Worktree: res.Worktree, Branch: res.Branch}
	if res.TabID != "" {
		want.Tabs = []string{res.TabID}
	}
	if !slices.Equal(got.Terminals, want.Terminals) || !slices.Equal(got.Tabs, want.Tabs) ||
		got.Worktree != want.Worktree || got.Branch != want.Branch {
		t.Errorf("reap = %+v, want %+v", got, want)
	}
	e.assertClean(t)

	again, err := e.d.Reap(t.Context(), 1, true)
	if err != nil {
		t.Fatalf("second reap: %v", err)
	}
	if len(again.Terminals)+len(again.Tabs) != 0 || again.Worktree != "" || again.Branch != "" {
		t.Errorf("second reap removed %+v", again)
	}
}

func TestReapInactiveHeadless(t *testing.T) {
	e := newEnv(t)
	e.d.App = nil
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := feature.Transition(e.root, feature.Request{Serial: 1, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	// The worker already died and was forgotten.
	if _, err := e.core.Kill(t.Context(), res.Terminal); err != nil {
		t.Fatal(err)
	}
	if err := e.core.Remove(t.Context(), res.Terminal); err != nil {
		t.Fatal(err)
	}
	got, err := e.d.Reap(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Terminals) != 0 || got.Worktree == "" || got.Branch == "" {
		t.Errorf("reap = %+v", got)
	}
	e.assertClean(t)
}

// A worker that boots and reports done (idle, unseen) gets its prompt: done is as ready as idle.
func TestDispatchSendsToDoneWorker(t *testing.T) {
	e := newEnv(t)
	e.core.After("terminal.keys", func(c hctest.Call) {
		e.must(e.core.SetStatus(c.Params.(hctest.KeysCall).Terminal, &hc.Status{State: hc.StatusDone, App: "claude-code"}))
	})
	res, err := e.d.DispatchFeature(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 {
		t.Errorf("sent = %q", sent)
	}
}

// lateGet is a core whose terminal reads after the first wait until ctx is done, as a read does
// when the deadline lands just before it.
type lateGet struct {
	hc.API
	gets int
}

func (l *lateGet) Get(ctx context.Context, target string) (hc.Terminal, error) {
	if l.gets++; l.gets > 1 {
		<-ctx.Done()
	}
	return l.API.Get(ctx, target)
}
