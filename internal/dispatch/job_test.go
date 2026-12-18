package dispatch_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A job with merges_after is dispatched at once, its prompt naming each job it merges after; a
// job without it gets no such section.
func TestDispatchJobMergesAfter(t *testing.T) {
	e := newEnv(t)
	testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md",
		"---\nstatus: ready\nmerges_after: [\"00012\"]\n---\n# rotor-00001 - The feature\n")
	testutil.WriteFile(t, e.root, "jobs/infra-00012/spec.md",
		"---\nstatus: merging\nbranch: rotor/00012-infra\npr: \"https://github.com/o/r/pull/4\"\n---\n# Terraform module\n")
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	prompt := e.lastSend(t)
	for _, want := range []string{"This job merges after other jobs",
		"- 00012 Terraform module (merging), branch rotor/00012-infra, PR https://github.com/o/r/pull/4",
		"your PR's checks may fail until they merge"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestDispatchJob(t *testing.T) {
	e := newEnv(t)
	res, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	plan := dispatch.JobPlanFor(e.d.Config, e.job(t))
	if plan.ID != feat1 || plan.Name != "proj-00001" || plan.Branch != "rotor/00001-rotor" || plan.Tab != "f-00001" ||
		plan.Worktree != filepath.Join(filepath.Dir(e.root), "proj-wt", "00001") {
		t.Fatalf("plan = %+v", plan)
	}
	if res.Plan != plan || res.Terminal == "" || res.TabID == "" {
		t.Fatalf("result = %+v", res)
	}
	if got := testutil.Git(t, plan.Worktree, "branch", "--show-current"); got != plan.Branch {
		t.Errorf("worktree on %q, want %q", got, plan.Branch)
	}
	rec, err := dispatch.LoadRecord(e.root, feat1)
	if err != nil || rec.Terminal != res.Terminal || rec.Tab != res.TabID {
		t.Errorf("record = %+v, %v", rec, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "state/workers/00001.json")); err != nil {
		t.Errorf("feature record: %v", err)
	}

	run := e.runCall(t)
	if run.Labels[hc.LabelJob] != "00001" || run.Labels[hc.LabelRole] != hc.RoleWorker ||
		run.Labels[hc.LabelProject] != "proj" {
		t.Errorf("labels = %v", run.Labels)
	}
	for k, want := range map[string]string{
		"ROTOR_JOB": "00001", "ROTOR_ROOT": e.root, "ROTOR_RESULT": filepath.Join(e.root, "state/results/00001.md"),
		"CLAUDECODE": "", "ROTOR_INBOX": inbox.Dir(e.d.Config.Data, 1),
	} {
		if got, ok := run.Env[k]; !ok || got != want {
			t.Errorf("env %s = %q (set %v), want %q", k, got, ok, want)
		}
	}
	if _, ok := run.Env["ROTOR_TICKET"]; ok {
		t.Errorf("a feature worker got ROTOR_TICKET: %v", run.Env)
	}
	if _, ok := run.Env["ROTOR_PROPOSALS"]; ok {
		t.Errorf("a feature worker got ROTOR_PROPOSALS: %v", run.Env)
	}

	b, err := os.ReadFile(dispatch.SettingsPath(e.d.Config.Data, plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	var settings dispatch.Settings
	if err := json.Unmarshal(b, &settings); err != nil {
		t.Fatal(err)
	}
	allow := strings.Join(settings.AutoMode.Allow, "\n")
	for _, want := range []string{"rotor ticket done", "rotor job submit", "rotor job ask", "rotor concern", plan.Branch} {
		if !strings.Contains(allow, want) {
			t.Errorf("settings allow no %q:\n%s", want, allow)
		}
	}
	if !strings.Contains(allow, inbox.Dir(e.d.Config.Data, 1)) {
		t.Errorf("settings don't allow reading the inbox:\n%s", allow)
	}
	for _, event := range []string{"PostToolUse", "Stop"} {
		groups := settings.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Type != "command" ||
			!strings.HasSuffix(groups[0].Hooks[0].Command, " inbox --hook") ||
			!strings.HasPrefix(groups[0].Hooks[0].Command, "/") && !strings.HasPrefix(groups[0].Hooks[0].Command, "'/") {
			t.Errorf("%s hooks = %+v", event, groups)
		}
	}
	if g := settings.Hooks["PostToolUse"]; len(g) == 1 && g[0].Matcher != "*" {
		t.Errorf("PostToolUse matcher = %q", g[0].Matcher)
	}
	if strings.Contains(allow, "rotor ticket submit") {
		t.Errorf("feature worker may submit a ticket:\n%s", allow)
	}

	prompt := e.lastSend(t)
	f := e.job(t)
	for _, want := range []string{
		"job 00001: rotor-00001 - The feature", f.Path, plan.Branch, plan.Worktree,
		"Rotor-Ticket: 00001/<NN>", "rotor ticket done <NN>", "rotor job submit", "subagents must not write", `rotor concern "<title>"`, "--ticket <NN>",
		"`just lint`", filepath.Join(e.root, "state/results/00001.md"),
		"- 00001/01 Base",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	// To do in blocked_by order: 04 before 02, which it blocks; 01 is done.
	i04, i02 := strings.Index(prompt, "- 00001/04 Dispatch and reap: "), strings.Index(prompt, "- 00001/02 Wire up: ")
	if i04 < 0 || i02 < 0 || i04 > i02 {
		t.Errorf("tickets out of order (04 at %d, 02 at %d):\n%s", i04, i02, prompt)
	}
	if strings.Contains(prompt, "died") {
		t.Errorf("fresh dispatch prompt mentions a dead worker:\n%s", prompt)
	}
	if strings.Contains(prompt, "merges after") {
		t.Errorf("prompt of a job without merges_after mentions it:\n%s", prompt)
	}

	if f.Status != ticket.InProgress || f.Worker != res.Terminal || f.Branch != plan.Branch || f.Worktree != plan.Worktree {
		t.Errorf("feature = %s worker %q branch %q worktree %q", f.Status, f.Worker, f.Branch, f.Worktree)
	}
	evs, _ := events.Read(e.root)
	last := evs[len(evs)-1]
	if last.Ticket != "00001" || last.From != "ready" || last.To != "in-progress" || last.Actor != "rotor" ||
		last.Detail != "worker "+res.Terminal {
		t.Errorf("last event = %+v", last)
	}
	// The tickets keep their checklist statuses.
	if tk := e.ticket(t); tk.Status != ticket.Ready {
		t.Errorf("ticket 04 is %s, want ready", tk.Status)
	}
}

func TestRedispatchJobListsDoneTickets(t *testing.T) {
	e := newEnv(t)
	first, err := e.d.DispatchJob(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	// The worker finishes ticket 04, leaves work in progress and dies.
	writeTicket(t, e.root, "04-dispatch-reap.md", "Dispatch and reap", "done", `"01"`)
	testutil.WriteFile(t, first.Worktree, "wip.txt", "half done\n")
	e.must(e.core.Finish(first.Terminal, 1))

	res, err := e.d.RedispatchJob(t.Context(), 1, "worker exited 1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Terminal == first.Terminal || res.Branch != first.Branch || res.Worktree != first.Worktree {
		t.Fatalf("redispatch = %+v, first %+v", res, first)
	}
	if b, err := os.ReadFile(filepath.Join(res.Worktree, "wip.txt")); err != nil || string(b) != "half done\n" {
		t.Errorf("work in progress lost: %q, %v", b, err)
	}
	if _, err := e.core.Get(t.Context(), first.Terminal); !hc.IsKind(err, hc.KindNotFound) {
		t.Errorf("dead worker still there: %v", err)
	}
	// The dead worker's tab is closed; the new one has a tab of its own.
	if _, _, ok := e.app.Layout().Tab(first.TabID); ok {
		t.Errorf("dead worker's tab %s still open", first.TabID)
	}
	if _, _, ok := e.app.Layout().Tab(res.TabID); !ok {
		t.Errorf("new tab %s not open", res.TabID)
	}
	if rec, err := dispatch.LoadRecord(e.root, feat1); err != nil || rec.Terminal != res.Terminal || rec.Tab != res.TabID {
		t.Errorf("record = %+v, %v; want %s in %s", rec, err, res.Terminal, res.TabID)
	}

	prompt := e.lastSend(t)
	done, todo, ok := strings.Cut(prompt, "Tickets to do")
	if !ok {
		t.Fatalf("no work list:\n%s", prompt)
	}
	if !strings.Contains(done, "- 00001/01 Base") || !strings.Contains(done, "- 00001/04 Dispatch and reap") {
		t.Errorf("done tickets not listed:\n%s", prompt)
	}
	if strings.Contains(todo, "00001/04") || strings.Contains(todo, "00001/01") || !strings.Contains(todo, "- 00001/02 Wire up") {
		t.Errorf("work list = %s", todo)
	}
	if !strings.Contains(prompt, "The worker before you on this job died") {
		t.Errorf("prompt doesn't say the worker died:\n%s", prompt)
	}

	f := e.job(t)
	if f.Status != ticket.InProgress || f.Worker != res.Terminal {
		t.Errorf("feature = %s worker %q", f.Status, f.Worker)
	}
	evs, _ := events.Read(e.root)
	last := evs[len(evs)-1]
	if last.Ticket != "00001" || last.From != "in-progress" || last.To != "in-progress" ||
		!strings.HasPrefix(last.Detail, "redispatch: worker exited 1; worker "+res.Terminal) {
		t.Errorf("last event = %+v", last)
	}

	// A live worker is never replaced.
	if _, err := e.d.RedispatchJob(t.Context(), 1, "again"); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("redispatch over a live worker: err = %v", err)
	}
}

// A job blocked by a superseded job dispatches once every replacement is done.
func TestDispatchJobPastSupersededBlocker(t *testing.T) {
	e := newEnv(t)
	testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md", "---\nstatus: ready\nblocked_by: [\"00002\"]\n---\n# rotor-00001 - The feature\n")
	testutil.WriteFile(t, e.root, "jobs/other-00002/spec.md", "---\nstatus: superseded\nsuperseded_by: [\"00003\"]\n---\n# y\n")
	testutil.WriteFile(t, e.root, "jobs/split-00003/spec.md", "---\nstatus: done\n---\n# z\n")
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatalf("dispatch past a resolved superseded blocker: %v", err)
	}
	if f := e.job(t); f.Status != ticket.InProgress {
		t.Errorf("status %s, want in-progress", f.Status)
	}
}

func TestDispatchJobRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, e *env)
		want  string
	}{
		{"not ready", func(t *testing.T, e *env) {
			testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md", "---\nstatus: draft\n---\n# x\n")
		}, "is draft, not ready"},
		{"inbox", func(t *testing.T, e *env) {
			testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md", "---\nstatus: ready\nkind: inbox\n---\n# x\n")
		}, "concern inbox"},
		{"blocked", func(t *testing.T, e *env) {
			testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md", "---\nstatus: ready\nblocked_by: [\"00002\"]\n---\n# x\n")
			testutil.WriteFile(t, e.root, "jobs/other-00002/spec.md", "---\nstatus: merging\n---\n# y\n")
		}, "00002 is merging"},
		{"blocked by a superseded job whose replacement isn't done", func(t *testing.T, e *env) {
			testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md", "---\nstatus: ready\nblocked_by: [\"00002\"]\n---\n# x\n")
			testutil.WriteFile(t, e.root, "jobs/other-00002/spec.md", "---\nstatus: superseded\nsuperseded_by: [\"00003\"]\n---\n# y\n")
			testutil.WriteFile(t, e.root, "jobs/split-00003/spec.md", "---\nstatus: review\n---\n# z\n")
		}, "00002 is superseded by unfinished [3]"},
		{"leftover worktree", func(t *testing.T, e *env) {
			testutil.Mkdir(t, filepath.Dir(e.root), "proj-wt", "00001")
		}, "reap 00001 first"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			tc.setup(t, e)
			_, err := e.d.DispatchJob(t.Context(), 1)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if f := e.job(t); f.Status == ticket.InProgress {
				t.Error("refused dispatch moved the feature")
			}
			if terms, _ := e.core.List(t.Context(), hc.ListParams{All: true}); len(terms) != 0 {
				t.Errorf("terminals left behind: %+v", terms)
			}
			if _, err := os.Stat(dispatch.RecordPath(e.root, feat1)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("worker record left behind (%v)", err)
			}
		})
	}
}

// A spike's worker gets $ROTOR_PROPOSALS, the proposals directory, made before it starts.
func TestDispatchSpikeProposalsEnv(t *testing.T) {
	e := newEnv(t)
	e.must(os.RemoveAll(filepath.Join(e.root, "jobs/rotor-00001/issues")))
	testutil.WriteFile(t, e.root, "jobs/rotor-00001/spec.md",
		"---\nstatus: ready\nkind: spike\n---\n# rotor-00001 - Can we?\n\n## Questions\n\n1. Can we?\n")
	if _, err := e.d.DispatchJob(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(e.root, "state/proposals/00001")
	if got := e.runCall(t).Env["ROTOR_PROPOSALS"]; got != want {
		t.Errorf("ROTOR_PROPOSALS = %q, want %q", got, want)
	}
	if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Errorf("proposals dir: %v", err)
	}
}
