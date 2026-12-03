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
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var id04 = ticket.ID{Feature: 1, Number: 4}

const ticketFmt = `---
title: %s
status: %s
blocked_by: [%s]
touches: []
attempts: 0
worker: ""
branch: ""
worktree: ""
pr: ""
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

// env is a project with ticket 04 ready (blocked by 01, done), a fake core and a fake app with the
// project's space open.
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
	writeTicket(t, root, "04-dispatch-reap.md", "Dispatch and reap", "ready", `"01"`)
	testutil.WriteFile(t, root, ".scratch/rotor-00001/spec.md", "# spec\n")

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

func (e *env) plan(t *testing.T) dispatch.Plan { return dispatch.PlanFor(e.d.Config, e.ticket(t)) }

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

// assertClean checks nothing dispatch made is left: no worktree, branch, tab or terminal.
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
	if _, err := os.Stat(dispatch.RecordPath(e.root, id04)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worker record left behind (%v)", err)
	}
}

func TestDispatch(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.plan(t)
	if plan.Name != "proj-00001-04" || plan.Branch != "rotor/00001-04-dispatch-reap" || plan.Tab != "t-04" ||
		plan.Worktree != filepath.Join(filepath.Dir(e.root), "proj-wt", "00001-04") {
		t.Fatalf("plan = %+v", plan)
	}
	if res.Terminal == "" || res.Space != e.space || res.TabID == "" || res.Headless != "" {
		t.Fatalf("result = %+v, want a worker in a tab of space %s", res, e.space)
	}
	rec, err := dispatch.LoadRecord(e.root, id04)
	if err != nil || rec != (dispatch.Record{Terminal: res.Terminal, Space: res.Space, Tab: res.TabID}) {
		t.Errorf("record = %+v, %v; result %+v", rec, err, res)
	}

	// Worktree on its own branch, with the worker's settings.
	if got := testutil.Git(t, plan.Worktree, "branch", "--show-current"); got != plan.Branch {
		t.Errorf("worktree on %q, want %q", got, plan.Branch)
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
	if settings.Permissions.DefaultMode != "auto" || !strings.Contains(strings.Join(settings.AutoMode.Allow, "\n"), plan.Branch) ||
		!strings.Contains(strings.Join(settings.AutoMode.Allow, "\n"), "rotor concern") {
		t.Errorf("settings = %s", b)
	}

	// The worker's terminal.
	run := e.runCall(t)
	wantArgv := []string{"claude", "--model", "haiku", "--settings", settingsPath}
	if !slices.Equal(run.Argv, wantArgv) || run.Cwd != plan.Worktree || run.Name != plan.Name {
		t.Errorf("run = %+v", run)
	}
	for k, want := range map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelTicket: "00001/04",
		app.LabelSpace: e.space, app.LabelTab: res.TabID,
	} {
		if run.Labels[k] != want {
			t.Errorf("label %s = %q, want %q (labels %v)", k, run.Labels[k], want, run.Labels)
		}
	}
	for k, want := range map[string]string{
		"ROTOR_TICKET": "00001/04", "ROTOR_ROOT": e.root, "ROTOR_RESULT": ticket.ResultPath(e.root, id04),
		"CLAUDECODE": "", "CLAUDE_CODE_SESSION_ID": "", "CLAUDE_CODE_ENTRYPOINT": "",
	} {
		if got, ok := run.Env[k]; !ok || got != want {
			t.Errorf("env %s = %q (set %v), want %q", k, got, ok, want)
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
	send := sends[0].(hc.SendParams)
	if send.If != "idle" || send.Terminal != res.Terminal || !strings.Contains(send.Text, e.ticket(t).Path) ||
		!strings.Contains(send.Text, "`just test`") {
		t.Errorf("send = %+v", send)
	}

	// The tab shows only the worker: the app's own terminal is gone.
	if _, tab, ok := e.app.Layout().Tab(res.TabID); !ok || tab.Name != "t-04" {
		t.Fatalf("tab %s: %+v", res.TabID, e.app.Layout())
	}
	if terms, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(terms) != 1 || terms[0].Address != res.Terminal {
		t.Errorf("core terminals = %+v", terms)
	}

	// The ticket records the worker.
	tk := e.ticket(t)
	if tk.Status != ticket.InProgress || tk.Worker != res.Terminal || tk.Branch != plan.Branch || tk.Worktree != plan.Worktree {
		t.Errorf("ticket = %s worker=%q branch=%q worktree=%q", tk.Status, tk.Worker, tk.Branch, tk.Worktree)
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
			res, err := e.d.Dispatch(t.Context(), id04)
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
			if e.ticket(t).Status != ticket.InProgress {
				t.Errorf("ticket %s", e.ticket(t).Status)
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
		{"trust keys fail", func(_ *testing.T, e *env) { e.core.Fail("terminal.keys", boom) }, "folder-trust prompt: boom", false},
		{"send refused", func(_ *testing.T, e *env) {
			e.core.Fail("terminal.send", hctest.ErrorKind("terminal.send", hc.KindStatusMismatch, "working, not idle"))
		}, "send:", false},
		{"ticket changed meanwhile", func(t *testing.T, e *env) {
			e.core.After("terminal.send", func(hctest.Call) {
				if _, _, err := ticket.Transition(e.root, ticket.Request{ID: id04, To: ticket.Failed, Actor: ticket.Human}); err != nil {
					t.Error(err)
				}
			})
		}, "not ready", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(t, e)
			_, err := e.d.Dispatch(t.Context(), id04)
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
			if tt.name != "ticket changed meanwhile" && e.ticket(t).Status != ticket.Ready {
				t.Errorf("ticket %s, want ready", e.ticket(t).Status)
			}
		})
	}
}

func TestDispatchKeepsExistingBranch(t *testing.T) {
	e := newEnv(t)
	plan := e.plan(t)
	testutil.Git(t, e.root, "branch", plan.Branch)
	e.core.Fail("terminal.send", errors.New("boom"))
	if _, err := e.d.Dispatch(t.Context(), id04); err == nil {
		t.Fatal("want error")
	}
	if ok, _ := (gitx.Git{}).BranchExists(t.Context(), e.root, plan.Branch); !ok {
		t.Error("rollback deleted a branch dispatch didn't create")
	}
	if _, err := os.Stat(plan.Worktree); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree left behind: %v", err)
	}
}

func TestDispatchRefuses(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(*testing.T, *env)
		wantErr string
	}{
		{"not ready", func(t *testing.T, e *env) {
			writeTicket(t, e.root, "04-dispatch-reap.md", "Dispatch and reap", "draft", "")
		}, "is draft, not ready"},
		{"blocker not done", func(t *testing.T, e *env) {
			writeTicket(t, e.root, "01-base.md", "Base", "review", "")
		}, "00001/01 is review"},
		{"concern in the inbox", func(t *testing.T, e *env) {
			testutil.WriteFile(t, e.root, ".scratch/rotor-00001/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Inbox\n")
		}, "is a concern in the inbox: it is never dispatched"},
		{"worktree exists", func(t *testing.T, e *env) { testutil.Mkdir(t, e.plan(t).Worktree) }, "already exists"},
		{"name taken", func(t *testing.T, e *env) {
			if _, err := e.core.Run(t.Context(), hc.RunParams{Name: "proj-00001-04"}); err != nil {
				t.Fatal(err)
			}
		}, "name_taken"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tt.setup(t, e)
			_, err := e.d.Dispatch(t.Context(), id04)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if e.ticket(t).Status == ticket.InProgress {
				t.Error("ticket moved")
			}
			if len(e.core.Sent("proj-00001-04")) != 0 {
				t.Error("prompt sent")
			}
		})
	}
}

func TestReap(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Reap(t.Context(), id04, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("reap of an in-progress ticket without force: %v", err)
	}
	if _, err := os.Stat(res.Worktree); err != nil {
		t.Fatalf("refused reap touched the worktree: %v", err)
	}

	got, err := e.d.Reap(t.Context(), id04, true)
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

	again, err := e.d.Reap(t.Context(), id04, true)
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
	res, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ticket.Transition(e.root, ticket.Request{ID: id04, To: ticket.Failed, Actor: ticket.Human}); err != nil {
		t.Fatal(err)
	}
	// The worker already died and was forgotten.
	if _, err := e.core.Kill(t.Context(), res.Terminal); err != nil {
		t.Fatal(err)
	}
	if err := e.core.Remove(t.Context(), res.Terminal); err != nil {
		t.Fatal(err)
	}
	got, err := e.d.Reap(t.Context(), id04, false)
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
	res, err := e.d.Dispatch(t.Context(), id04)
	if err != nil {
		t.Fatal(err)
	}
	if sent := e.core.Sent(res.Terminal); len(sent) != 1 {
		t.Errorf("sent = %q", sent)
	}
}
