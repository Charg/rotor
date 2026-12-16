package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// reapBoard is an action board on a git repository, holding the lock (it has a dispatcher), whose
// job 00001 is in status with worker terminal w, labelled into tab in the app. exited finishes
// w.
func reapBoard(t *testing.T, opts Options, status string, exited bool) (b *actionBoard, w, tab string) {
	t.Helper()
	b = newActionBoard(t, opts)
	testutil.Git(t, b.root, "init", "-q", "-b", "main")
	testutil.Git(t, b.root, "commit", "-q", "--allow-empty", "-m", "init")
	ctx := t.Context()
	sp, err := b.app.NewSpace(ctx, app.NewSpace{Name: "rotor"})
	if err != nil {
		t.Fatal(err)
	}
	cr, err := b.app.NewTab(ctx, app.NewTab{Space: sp.Space, Name: "f-00001"})
	if err != nil {
		t.Fatal(err)
	}
	term, err := b.core.Run(ctx, hc.RunParams{Labels: map[string]string{
		hc.LabelProject: "rotor", hc.LabelRole: hc.RoleWorker, hc.LabelJob: "00001",
		app.LabelSpace: sp.Space, app.LabelTab: cr.Tab}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.app.AddTerminal(cr.Tab, term.Address); err != nil {
		t.Fatal(err)
	}
	if exited {
		if err := b.core.Finish(term.Address, 1); err != nil {
			t.Fatal(err)
		}
	}
	stream := b.core.Subscribe(ctx, hc.SubscribeParams{Labels: map[string]string{hc.LabelProject: "rotor"}})
	drain(t, b.Model, stream)
	testutil.WriteFile(t, b.root, "jobs/rotor-00001/spec.md",
		"---\nstatus: "+status+"\nworker: "+term.Address+"\n---\n# The feature\n")
	if !b.opts.ReadOnly {
		cfg := config.Default(b.root)
		cfg.Data = b.root
		cfg.Project, cfg.WorktreeRoot = "rotor", t.TempDir()
		b.opts.Config, b.opts.Dispatcher = cfg, NewDispatcher(cfg, b.core, b.app)
	}
	b.reload(t)
	b.keys(t, "b", "d")
	b.pickJob(t, 1)
	return b, term.Address, cr.Tab
}

// leftoverPass is a reconcile pass that holds job 00001 back over a leftover.
func leftoverPass() ReconcileMsg {
	return ReconcileMsg{Pass: reconcile.Pass{Waiting: []reconcile.Wait{{
		ID: ticket.JobID(1), Kind: reconcile.WaitLeftover, Reason: "old worker t1 live: reap it, or fail and retry to resume",
		Left: []string{"terminal t1"}, Unsafe: []string{"terminal t1 is live"},
	}}}}
}

func (b *actionBoard) tabOpen(tab string) bool {
	_, _, ok := b.app.Layout().Tab(tab)
	return ok
}

func (b *actionBoard) terminalExists(t *testing.T, addr string) bool {
	t.Helper()
	_, err := b.core.Get(context.Background(), addr)
	return err == nil
}

// D on a ready job an exited worker left behind lists what goes, then reaps it: the board's
// own dispatcher, through action.Reap as rotor reap does.
func TestActionReapLeftover(t *testing.T) {
	b, w, tab := reapBoard(t, Options{}, "ready", true)
	if slices.Contains(b.actionHints(), "D reap") {
		t.Errorf("D reap hinted with no leftover wait: %v", b.actionHints())
	}
	send(t, b.Model, leftoverPass())
	if !slices.Contains(b.actionHints(), "D reap") {
		t.Errorf("no D reap hint with a leftover wait: %v", b.actionHints())
	}

	b.keys(t, "D")
	want := "reap 00001: terminal " + w + ", tab " + tab + "?"
	if b.mode != modeConfirm || b.confirm.prompt != want {
		t.Fatalf("mode %v, prompt %q, want %q", b.mode, b.confirm.prompt, want)
	}
	b.keys(t, "n")
	if !b.terminalExists(t, w) || !b.tabOpen(tab) {
		t.Fatal("cancelled reap removed something")
	}

	// An earlier run's PR snapshot goes with the rest, as rotor reap and the reconciler's reap do.
	if _, err := merge.SavePRSnapshot(b.root, ticket.JobID(1), merge.PRSnapshot{URL: "https://github.com/o/r/pull/9"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b.keys(t, "D", "y")
	b.wantNotice(t, "00001: removed terminals "+w+"; tabs "+tab, false)
	if b.terminalExists(t, w) || b.tabOpen(tab) {
		t.Errorf("terminal %s or tab %s still there", w, tab)
	}
	if _, ok, err := merge.LoadPRSnapshot(b.root, ticket.JobID(1)); ok || err != nil {
		t.Errorf("PR snapshot left after reap: ok %v, %v", ok, err)
	}
	if f := b.job(t); f.Status != ticket.Ready {
		t.Errorf("reap moved the feature to %s", f.Status)
	}

	b.keys(t, "D")
	if b.mode != modeBoard {
		t.Error("asked to reap nothing")
	}
	b.wantNotice(t, "00001: nothing to reap", false)
}

// D on an active job warns that its worker stops and its uncommitted work is lost, then forces
// the reap.
func TestActionReapActiveForces(t *testing.T) {
	b, w, _ := reapBoard(t, Options{}, "in-progress", false)
	wt := dispatchWorktree(b, t)
	testutil.Git(t, b.root, "worktree", "add", "-q", "-b", "rotor/00001-rotor", wt)
	testutil.WriteFile(t, wt, "wip.txt", "uncommitted\n")

	b.keys(t, "D")
	if b.mode != modeConfirm {
		t.Fatalf("D on an in-progress feature: no confirmation (notice %q)", b.notice)
	}
	for _, s := range []string{"00001 is in-progress: reaping stops its worker and loses uncommitted changes",
		"terminal " + w, "worktree " + wt, "branch rotor/00001-rotor"} {
		if !strings.Contains(b.confirm.prompt, s) {
			t.Errorf("prompt %q lacks %q", b.confirm.prompt, s)
		}
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001: removed terminals "+w, false)
	if b.terminalExists(t, w) {
		t.Errorf("worker %s still there", w)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree %s still there: %v", wt, err)
	}
	if f := b.job(t); f.Status != ticket.InProgress {
		t.Errorf("reap moved the feature to %s", f.Status)
	}
}

// D on a ready job whose worktree holds work says what is lost.
func TestActionReapNamesUnsafe(t *testing.T) {
	b, w, _ := reapBoard(t, Options{}, "ready", true)
	wt := dispatchWorktree(b, t)
	testutil.Git(t, b.root, "worktree", "add", "-q", "-b", "rotor/00001-rotor", wt)
	testutil.Git(t, wt, "commit", "-q", "--allow-empty", "-m", "work")
	b.keys(t, "D")
	if want := "branch rotor/00001-rotor (branch has 1 commit)?"; b.mode != modeConfirm || !strings.HasSuffix(b.confirm.prompt, want) {
		t.Fatalf("mode %v, prompt %q, want it to end %q", b.mode, b.confirm.prompt, want)
	}
	b.keys(t, "y")
	b.wantNotice(t, "00001: removed terminals "+w, false)
}

// D on an active job whose worktree root is reached through a symlink still lists and reports
// the worktree: git prints worktrees by their resolved paths (macOS's /tmp is /private/tmp).
func TestActionReapSymlinkedWorktree(t *testing.T) {
	b, w, _ := reapBoard(t, Options{}, "in-progress", false)
	link := filepath.Join(t.TempDir(), "wt")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	cfg := b.opts.Config
	cfg.WorktreeRoot = link
	b.opts.Config, b.opts.Dispatcher = cfg, NewDispatcher(cfg, b.core, b.app)
	wt := dispatchWorktree(b, t)
	testutil.Git(t, b.root, "worktree", "add", "-q", "-b", "rotor/00001-rotor", wt)
	testutil.WriteFile(t, wt, "wip.txt", "uncommitted\n")

	b.keys(t, "D")
	if b.mode != modeConfirm {
		t.Fatalf("D on an in-progress feature: no confirmation (notice %q)", b.notice)
	}
	for _, s := range []string{"terminal " + w, "worktree " + wt, "branch rotor/00001-rotor"} {
		if !strings.Contains(b.confirm.prompt, s) {
			t.Errorf("prompt %q lacks %q", b.confirm.prompt, s)
		}
	}
	b.keys(t, "y")
	b.wantNotice(t, "worktree "+wt, false)
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree %s still there: %v", wt, err)
	}
}

func dispatchWorktree(b *actionBoard, t *testing.T) string {
	t.Helper()
	f, err := job.Find(b.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	return b.opts.Config.WorktreeDir() + "/" + f.ID()
}

// D changes things: a read-only board refuses it, and strikes its hint through.
func TestActionReapReadOnly(t *testing.T) {
	b, w, _ := reapBoard(t, Options{ReadOnly: true}, "ready", true)
	send(t, b.Model, leftoverPass())
	if foot := b.footer(200, 0); !strings.Contains(foot, stStruck.Render("D reap")) {
		t.Errorf("read-only board: D reap not struck through in %q", foot)
	}
	b.keys(t, "D")
	if b.mode != modeBoard {
		t.Error("read-only board asked to reap")
	}
	b.wantNotice(t, "D: read-only board", true)
	if !b.terminalExists(t, w) {
		t.Error("read-only board reaped")
	}
}
