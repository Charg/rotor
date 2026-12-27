package ship_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hook"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

var pid = ticket.JobID(7)

func TestNextPreview(t *testing.T) {
	at := func(sha string, o preview.Outcome, bounced bool) *preview.Attempt {
		return &preview.Attempt{SHA: sha, Outcome: o, Bounced: bounced}
	}
	for _, tc := range []struct {
		name    string
		rec     preview.Record
		head    string
		changed []string
		when    []string
		want    ship.Decision
	}{
		{name: "entered merging", head: "h", want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "entered merging"}},
		{name: "no head", rec: preview.Record{}},
		{name: "built at head", rec: preview.Record{Attempt: at("h", preview.Built, false)}, head: "h"},
		{name: "skipped at head", rec: preview.Record{Attempt: at("h", preview.Skipped, false)}, head: "h"},
		{name: "failed at head, not sent back yet", rec: preview.Record{Attempt: at("h", preview.Failed, false)}, head: "h"},
		{name: "failed at head and sent back: back in merging", rec: preview.Record{Attempt: at("h", preview.Failed, true)}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "back in merging"}},
		{name: "new head", rec: preview.Record{Attempt: at("old", preview.Built, false)}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "new head"}},
		{name: "building waits", rec: preview.Record{Attempt: at("old", preview.Building, false)}, head: "h"},
		{name: "request rebuilds a built head", rec: preview.Record{Attempt: at("h", preview.Built, false), Request: &preview.Request{}}, head: "h",
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "requested"}},
		{name: "when: nothing matches", head: "h", changed: []string{"docs/x.md"}, when: []string{"app/**"},
			want: ship.Decision{Step: ship.Skip, SHA: "h", Reason: "no change matches when"}},
		{name: "when: a match", head: "h", changed: []string{"app/main.go"}, when: []string{"app/**"},
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "entered merging"}},
		{name: "when: diff unknown builds", head: "h", when: []string{"app/**"},
			want: ship.Decision{Step: ship.Build, SHA: "h", Reason: "entered merging"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ship.NextPreview(tc.rec, tc.head, tc.changed, tc.when); got != tc.want {
				t.Fatalf("NextPreview = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// headGit is a git whose every worktree is at head.
type headGit struct{ head string }

func (g *headGit) Rev(context.Context, string, string) (string, error) { return g.head, nil }

type previewEnv struct {
	p   ship.Previewer
	git *headGit
	run *fakeRunner
	now time.Time
}

func newPreviewEnv(t *testing.T) *previewEnv {
	t.Helper()
	root := t.TempDir()
	cfg := config.Default(root)
	cfg.Data, cfg.Repo = t.TempDir(), "app"
	cfg.Preview = config.Preview{Build: []string{"build"}, Deliver: []string{"deliver"}, Timeout: time.Minute}
	wt := t.TempDir()
	e := &previewEnv{git: &headGit{head: "sha1"}, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	e.run = &fakeRunner{do: func(r run) error {
		if r.command == "build" {
			return os.WriteFile(filepath.Join(r.env[preview.EnvArtifacts], r.env[preview.EnvSHA]+".apk"), nil, 0o644)
		}
		return nil
	}}
	e.p = ship.Previewer{Config: cfg, Git: e.git, Run: e.run.Run, Now: func() time.Time { return e.now }, LaneWait: 50 * time.Millisecond,
		Target: preview.Target{ID: pid, Branch: "rotor/00007-x", Worktree: wt, Slot: 3}}
	return e
}

func (e *previewEnv) record(t *testing.T) preview.Record {
	t.Helper()
	r, err := preview.Load(e.p.Config.Data, pid)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A preview builds in the job's worktree with the job's environment, keeps only its own
// artifacts and queues their delivery; a new head's build replaces the old head's artifacts.
func TestPreviewBuild(t *testing.T) {
	e := newPreviewEnv(t)
	a, err := e.p.Build(t.Context(), "sha1")
	if err != nil || a.Outcome != preview.Built || !a.Ran {
		t.Fatalf("Build = %+v, %v", a, err)
	}
	rc := e.p.Config
	r := e.run.runs[0]
	want := map[string]string{
		"ROTOR_ROOT": rc.Root, "ROTOR_REPO": "app", "ROTOR_PROJECT": rc.DataName(), "ROTOR_PREVIEW_SHA": "sha1",
		"ROTOR_ARTIFACTS": filepath.Join(rc.Data, "state", "artifacts", "app", "preview", ".building-00007"),
		"ROTOR_JOB":       "00007", "ROTOR_BRANCH": "rotor/00007-x", "ROTOR_WORKTREE": e.p.Target.Worktree, "ROTOR_SLOT": "3",
	}
	if r.dir != e.p.Target.Worktree || !maps.Equal(r.env, want) {
		t.Fatalf("ran in %s with %v, want the worktree with %v", r.dir, r.env, want)
	}
	rec := e.record(t)
	if rec.Built != "sha1" || rec.Repo != "app" || rec.Delivery == nil || rec.Delivery.SHA != "sha1" || rec.Gate("sha1") != preview.GateReady {
		t.Fatalf("record = %+v", rec)
	}
	dir := preview.ArtifactsDir(rc, pid)
	if _, err := os.Stat(filepath.Join(dir, "sha1.apk")); err != nil {
		t.Fatalf("artifact: %v", err)
	}

	e.git.head = "sha2"
	if _, err := e.p.Build(t.Context(), "sha2"); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "sha2.apk" {
		t.Fatalf("artifacts after the new head = %v, want only sha2's", ents)
	}
	if rec := e.record(t); rec.Built != "sha2" || rec.Delivery.SHA != "sha2" || rec.Gate("sha1") != preview.GateWait {
		t.Fatalf("record = %+v", rec)
	}
}

// A failed build keeps the output's tail and the previous head's build.
func TestPreviewBuildFails(t *testing.T) {
	e := newPreviewEnv(t)
	if _, err := e.p.Build(t.Context(), "sha1"); err != nil {
		t.Fatal(err)
	}
	e.git.head = "sha2"
	e.run.do = func(run) error {
		return &hook.Error{Command: "build", Err: errors.New("exit status 1"), Tail: "R.java not found"}
	}
	a, err := e.p.Build(t.Context(), "sha2")
	if err != nil || a.Outcome != preview.Failed || !strings.Contains(a.Tail, "R.java not found") {
		t.Fatalf("Build = %+v, %v", a, err)
	}
	rec := e.record(t)
	if rec.Gate("sha2") != preview.GateFailed || rec.Built != "sha1" {
		t.Fatalf("record = %+v", rec)
	}
	if _, err := os.Stat(filepath.Join(preview.ArtifactsDir(e.p.Config, pid), "sha1.apk")); err != nil {
		t.Fatalf("the previous build went: %v", err)
	}
	// An empty $ROTOR_ARTIFACTS fails too.
	e.run.do = func(run) error { return nil }
	if a, _ := e.p.Build(t.Context(), "sha2"); a.Outcome != preview.Failed || !strings.Contains(a.Tail, "empty") {
		t.Fatalf("empty build = %+v", a)
	}
}

// A worktree no longer at the head asked for builds nothing and clears the claim, so the next pass
// builds the new head.
func TestPreviewBuildHeadMoved(t *testing.T) {
	e := newPreviewEnv(t)
	if _, err := preview.Update(e.p.Config.Data, pid, func(r *preview.Record) error {
		r.Attempt = &preview.Attempt{SHA: "sha1", Outcome: preview.Building, Started: e.now}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.git.head = "sha2"
	if _, err := e.p.Build(t.Context(), "sha1"); !errors.Is(err, ship.ErrHeadMoved) {
		t.Fatalf("Build = %v, want ErrHeadMoved", err)
	}
	if rec := e.record(t); rec.Attempt != nil || len(e.run.runs) != 0 {
		t.Fatalf("record = %+v, runs %v", rec, e.run.runs)
	}
}

// Previews build through ship's lane.
func TestPreviewBuildLaneBusy(t *testing.T) {
	e := newPreviewEnv(t)
	release, ok, err := ship.TryLane(e.p.Config.Data)
	if err != nil || !ok {
		t.Fatalf("TryLane = %v, %v", ok, err)
	}
	defer release()
	if _, err := e.p.Build(t.Context(), "sha1"); !errors.Is(err, ship.ErrBusy) {
		t.Fatalf("Build while busy = %v, want ErrBusy", err)
	}
	if len(e.run.runs) != 0 {
		t.Fatalf("ran %v", e.run.runs)
	}
}

func TestSkipPreview(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := ship.SkipPreview(data, pid, "app", "h", "no change matches when", now); err != nil {
		t.Fatal(err)
	}
	rec, _ := preview.Load(data, pid)
	if rec.Gate("h") != preview.GateReady || rec.Attempt.Outcome != preview.Skipped || rec.Ran() {
		t.Fatalf("record = %+v", rec.Attempt)
	}
}

// A preview build that goes without a result is tried again, until MaxLostStarts in a row fail it.
func TestMarkPreviewLost(t *testing.T) {
	data := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 1; i <= ship.MaxLostStarts; i++ {
		if _, err := preview.Update(data, pid, func(r *preview.Record) error {
			r.Attempt = &preview.Attempt{SHA: "h", Outcome: preview.Building, Started: now, Ran: i%2 == 0}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := ship.MarkPreviewLost(data, pid, now); err != nil {
			t.Fatal(err)
		}
		rec, _ := preview.Load(data, pid)
		if i < ship.MaxLostStarts {
			if rec.Attempt != nil || rec.LostStarts != i {
				t.Fatalf("loss %d: %+v", i, rec)
			}
			if d := ship.NextPreview(rec, "h", nil, nil); d.Step != ship.Build {
				t.Fatalf("loss %d: NextPreview = %+v, want the head built again", i, d)
			}
			continue
		}
		if rec.Gate("h") != preview.GateFailed || rec.LostStarts != 0 {
			t.Fatalf("loss %d: %+v", i, rec.Attempt)
		}
	}
}

// previewJob adds merging job 00007 on branch rotor/00007-x, one commit changing app/main.go
// ahead of main, to hookEnv's repo with [preview] on, and returns the branch head.
func previewJob(t *testing.T, h *ship.Hook, cfg *config.Config) (*job.Job, string) {
	t.Helper()
	cfg.Preview = config.Preview{Build: []string{"build"}, Deliver: []string{"deliver"}, Timeout: time.Minute}
	h.D.Config = *cfg
	testutil.Git(t, cfg.Root, "checkout", "-q", "-b", "rotor/00007-x")
	testutil.WriteFile(t, cfg.Root, "app/main.go", "package main\n")
	testutil.Git(t, cfg.Root, "add", ".")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "app")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
	testutil.Git(t, cfg.Root, "checkout", "-q", "main")
	testutil.WriteFile(t, cfg.Data, "jobs/x-00007/spec.md", "---\nstatus: merging\nbranch: rotor/00007-x\n---\n# X\n")
	f, err := job.Find(cfg.Data, 7)
	if err != nil {
		t.Fatal(err)
	}
	return f, head
}

func TestHookObservePreview(t *testing.T) {
	h, _, cfg := hookEnv(t)
	f, head := previewJob(t, h, &cfg)
	pf := h.ObservePreview(t.Context(), cfg, f)
	if pf.Err != "" || pf.Head != head || !pf.Merging || pf.ID != pid || pf.Changed != nil {
		t.Fatalf("facts = %+v, want head %s and no diff without when", pf, head)
	}
	cfg.Preview.When = []string{"docs/**"}
	pf = h.ObservePreview(t.Context(), cfg, f)
	if !slices.Equal(pf.Changed, []string{"app/main.go"}) {
		t.Fatalf("changed = %q, want the job's diff against origin/main", pf.Changed)
	}
	if d := ship.NextPreview(pf.Record, pf.Head, pf.Changed, pf.When); d.Step != ship.Skip {
		t.Fatalf("NextPreview = %+v, want a skip", d)
	}
}

// StartPreview claims the build in the job's preview record and runs rotor ship run --job in a
// labelled previewer terminal, never labelled with the job; a second start is refused while it is
// live.
func TestHookStartPreview(t *testing.T) {
	h, core, cfg := hookEnv(t)
	_, head := previewJob(t, h, &cfg)
	if err := h.StartPreview(t.Context(), pid, head, false); err != nil {
		t.Fatal(err)
	}
	rec, _ := preview.Load(cfg.Data, pid)
	if !rec.Building() || rec.Attempt.SHA != head || rec.Attempt.Terminal == "" || rec.Attempt.Ran || rec.Repo != cfg.Repo {
		t.Fatalf("record = %+v", rec.Attempt)
	}
	term, err := core.Get(t.Context(), rec.Attempt.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if term.Label(hc.LabelRole) != hc.RolePreviewer || term.Label(hc.LabelPreview) != "00007" || term.Job() != "" || !term.Previews("00007") {
		t.Errorf("labels = %v", term.Labels)
	}
	if got := strings.Join(term.Argv, " "); got != "/bin/rotor ship run --job 00007 --sha "+head {
		t.Errorf("runs %q", got)
	}
	if err := h.StartPreview(t.Context(), pid, head, false); !errors.Is(err, ship.ErrBusy) {
		t.Errorf("second start = %v, want ErrBusy", err)
	}
	// A delivery of a head with no build is refused.
	if err := core.Finish(rec.Attempt.Terminal, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := preview.Update(cfg.Data, pid, func(r *preview.Record) error { r.Attempt.Outcome = preview.Failed; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := h.StartPreview(t.Context(), pid, head, true); !errors.Is(err, ship.ErrNotKept) {
		t.Errorf("deliver an unbuilt preview = %v, want ErrNotKept", err)
	}
}

// A built preview is delivered with its artifacts; a failed try backs off (Backoff) and keeps
// the first failure, until a try succeeds. A newer head's build replaces a pending delivery, and
// a head that isn't kept can't be delivered.
func TestPreviewDeliver(t *testing.T) {
	e := newPreviewEnv(t)
	if _, err := e.p.Build(t.Context(), "sha1"); err != nil {
		t.Fatal(err)
	}
	offline := true
	e.run.do = func(r run) error {
		if r.command == "deliver" && offline {
			return errors.New("adb: device offline")
		}
		if r.command == "build" {
			return os.WriteFile(filepath.Join(r.env[preview.EnvArtifacts], r.env[preview.EnvSHA]+".apk"), nil, 0o644)
		}
		return nil
	}
	start := e.now
	for try := 1; try <= 2; try++ {
		d, err := e.p.Deliver(t.Context(), "")
		if err == nil || d == nil || d.Attempts != try || !d.FirstFailure.Equal(start) || !d.Next.Equal(e.now.Add(ship.Backoff(try))) ||
			!strings.Contains(d.Error, "device offline") {
			t.Fatalf("try %d: Deliver = %+v, %v", try, d, err)
		}
		if ship.PreviewDeliveryDue(e.record(t), d.Next.Add(-time.Second)) {
			t.Errorf("try %d: due before its backoff", try)
		}
		e.now = d.Next
	}
	last := e.run.runs[len(e.run.runs)-1]
	if last.env[preview.EnvArtifacts] != preview.ArtifactsDir(e.p.Config, pid) || last.env[preview.EnvJob] != "00007" || last.dir != e.p.Target.Worktree {
		t.Errorf("delivered in %s with %v", last.dir, last.env)
	}
	offline = false
	if d, err := e.p.Deliver(t.Context(), "sha1"); err != nil || d != nil {
		t.Fatalf("Deliver = %+v, %v", d, err)
	}
	if rec := e.record(t); rec.Delivered != "sha1" || rec.Delivery != nil {
		t.Fatalf("record after the delivery = %+v", rec)
	}

	offline = true
	e.git.head = "sha2"
	if _, err := e.p.Build(t.Context(), "sha2"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.Deliver(t.Context(), ""); err == nil {
		t.Fatal("delivery while offline succeeded")
	}
	e.git.head = "sha3"
	if _, err := e.p.Build(t.Context(), "sha3"); err != nil {
		t.Fatal(err)
	}
	if rec := e.record(t); rec.Delivery == nil || rec.Delivery.SHA != "sha3" || rec.Delivery.Attempts != 0 || !rec.Delivery.FirstFailure.IsZero() {
		t.Fatalf("a newer build didn't replace the pending delivery: %+v", rec.Delivery)
	}
	if _, err := e.p.Deliver(t.Context(), "sha2"); !errors.Is(err, ship.ErrNotKept) {
		t.Errorf("Deliver of a replaced build: %v", err)
	}
}
