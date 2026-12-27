package reconcile_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// fakeShip is a ship hook over the real record: heads are each repo's default branch head, and
// start does what a ship terminal would.
type fakeShip struct {
	data    string
	mu      sync.Mutex
	heads   map[string]string
	changed []string
	starts  []string
	start   func(repo, sha string, deliver bool) error
	// previewHeads are the merging jobs' branch heads, by serial; previewStart runs on each
	// StartPreview.
	previewHeads map[int]string
	previewStart func(id ticket.ID, sha string, deliver bool) error
}

func (f *fakeShip) ObservePreview(_ context.Context, rc config.Config, j *job.Job) ship.PreviewFacts {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := ticket.JobID(j.Serial)
	rec, err := preview.Load(f.data, id)
	pf := ship.PreviewFacts{ID: id, Repo: rc.Repo, Merging: j.Status == ticket.Merging, When: rc.Preview.When, Head: f.previewHeads[j.Serial], Record: rec}
	if err != nil {
		pf.Err = err.Error()
	}
	return pf
}

func (f *fakeShip) StartPreview(_ context.Context, id ticket.ID, sha string, deliver bool) error {
	f.mu.Lock()
	what := "preview"
	if deliver {
		what = "preview-deliver"
	}
	f.starts = append(f.starts, what+" "+id.String()+" "+sha)
	start := f.previewStart
	f.mu.Unlock()
	if start == nil {
		return nil
	}
	return start(id, sha, deliver)
}

func (f *fakeShip) Observe(_ context.Context, rc config.Config) ship.Facts {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, err := ship.Load(f.data, rc.Repo)
	facts := ship.Facts{Repo: rc.Repo, When: rc.Ship.When, Head: f.heads[rc.Repo], Record: rec, Changed: f.changed}
	if err != nil {
		facts.Err = err.Error()
	}
	return facts
}

func (f *fakeShip) LaneBusy() (bool, error) { return ship.LaneBusy(f.data) }

func (f *fakeShip) Start(_ context.Context, repo, sha string, deliver bool) error {
	f.mu.Lock()
	what := "build"
	if deliver {
		what = "deliver"
	}
	f.starts = append(f.starts, what+" "+repo+" "+sha)
	start := f.start
	f.mu.Unlock()
	if start == nil {
		return nil
	}
	return start(repo, sha, deliver)
}

func (f *fakeShip) started() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

// shipProject is a git repo with [ship] on, its config and the repo's name.
func shipProject(t *testing.T) (config.Config, string, string) {
	t.Helper()
	root := testutil.GitRepo(t)
	cfg := newConfig(root, 1)
	cfg.Data = t.TempDir()
	cfg.WorktreeRoot = filepath.Join(t.TempDir(), "wt")
	cfg.Ship = config.Ship{Build: []string{"build"}, Deliver: []string{"deliver"}, Timeout: time.Minute, Keep: 5}
	rc := cfg.ProjectOf().Primary().Config
	return cfg, rc.Repo, testutil.Git(t, root, "rev-parse", "HEAD")
}

func shipper(rc config.Config, run ship.Runner) ship.Shipper {
	return ship.Shipper{Config: rc, Git: gitx.Git{}, Run: run, LaneWait: 5 * time.Second}
}

// writeArtifact is a build command that makes one artifact.
func writeArtifact(env map[string]string) error {
	return os.WriteFile(filepath.Join(env[ship.EnvArtifacts], "app.apk"), []byte("apk"), 0o644)
}

// A pass only starts a build: it returns while the build still runs, and a later pass sees the
// outcome in the record.
func TestPassStartsBuildWithoutWaiting(t *testing.T) {
	cfg, repo, head := shipProject(t)
	rc := cfg.ProjectOf().Primary().Config
	release, running := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	block := func(_ context.Context, _ string, env map[string]string, command string, _ time.Duration, _ io.Writer) error {
		if command == "build" {
			close(running)
			<-release
			return writeArtifact(env)
		}
		return nil
	}
	fs := &fakeShip{data: cfg.Data, heads: map[string]string{repo: head}}
	fs.start = func(_, sha string, deliver bool) error {
		if deliver {
			return nil
		}
		go func() {
			_, err := shipper(rc, block).Build(context.Background(), sha)
			done <- err
		}()
		return nil
	}
	r := &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{cfg.Root}, Ship: fs}
	p := r.Pass(t.Context())
	if p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fs.started(); !slices.Equal(got, []string{"build " + repo + " " + head}) {
		t.Fatalf("starts = %q", got)
	}
	select {
	case <-running:
	case <-time.After(10 * time.Second):
		t.Fatal("the build never ran")
	}
	// The pass returned while the build runs; the next one starts nothing beside it.
	if rec, _ := ship.Load(cfg.Data, repo); !rec.Building() || rec.Attempt.SHA != head {
		t.Fatalf("record while building = %+v", rec)
	}
	if p := r.Pass(t.Context()); p.Err != nil || len(fs.started()) != 1 {
		t.Fatalf("second pass: %v, starts %q", p.Err, fs.started())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec, _ := ship.Load(cfg.Data, repo)
	if rec.Shipped != head || rec.Attempt.Outcome != ship.Built {
		t.Fatalf("record after the build = %+v", rec)
	}
	r.Pass(t.Context())
	if got := fs.started(); !slices.Equal(got, []string{"build " + repo + " " + head, "deliver " + repo + " " + head}) {
		t.Fatalf("starts after the build = %q, want its delivery", got)
	}
}

// After a restart during a build, a new reconciler starts no second build of the same commit:
// not while the build holds the lane, and not once it is found ended without a result.
func TestRestartDuringBuild(t *testing.T) {
	cfg, repo, head := shipProject(t)
	clock := time.Now().UTC()
	if _, err := ship.Update(cfg.Data, repo, func(r *ship.Record) error {
		r.Attempt = &ship.Attempt{SHA: head, Outcome: ship.Building, Started: clock.Add(-time.Hour), Ran: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	releaseLane, ok, err := ship.TryLane(cfg.Data)
	if err != nil || !ok {
		t.Fatalf("TryLane = %v, %v", ok, err)
	}
	fs := &fakeShip{data: cfg.Data, heads: map[string]string{repo: head}}
	newReconciler := func() *reconcile.Reconciler {
		return &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{cfg.Root}, Ship: fs,
			Now: func() time.Time { return clock }}
	}
	newReconciler().Pass(t.Context())
	if got := fs.started(); len(got) != 0 {
		t.Fatalf("starts while the build holds the lane = %q", got)
	}
	// The build's process dies: the lane is free and no terminal runs it.
	releaseLane()
	newReconciler().Pass(t.Context())
	if got := fs.started(); len(got) != 0 {
		t.Fatalf("starts after the build died = %q", got)
	}
	rec, _ := ship.Load(cfg.Data, repo)
	if rec.Attempt == nil || rec.Attempt.Outcome != ship.Failed || !strings.Contains(rec.Attempt.Tail, "without a result") {
		t.Fatalf("record = %+v, want the lost build failed", rec)
	}
}

// Each outcome logs one event on the repo's ship key: building, built, failed, skipped,
// delivering, delivered and a failed delivery.
func TestShipEvents(t *testing.T) {
	cfg, repo, _ := shipProject(t)
	rc := cfg.ProjectOf().Primary().Config
	var failBuild, failDeliver bool
	run := func(_ context.Context, _ string, env map[string]string, command string, _ time.Duration, _ io.Writer) error {
		switch {
		case command == "build" && failBuild:
			return errors.New("compile error")
		case command == "build":
			return writeArtifact(env)
		case failDeliver:
			return errors.New("phone offline")
		}
		return nil
	}
	// The terminal's work runs once the pass that started it has returned, as a real one would.
	var work []func()
	fs := &fakeShip{data: cfg.Data, heads: map[string]string{}}
	fs.start = func(_, sha string, deliver bool) error {
		s := shipper(rc, run)
		work = append(work, func() {
			if deliver {
				_, _ = s.Deliver(context.Background(), sha)
				return
			}
			_, _ = s.Build(context.Background(), sha)
		})
		return nil
	}
	r := &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{cfg.Root}, Ship: fs}
	commits := map[string]string{}
	pass := func(name string) {
		t.Helper()
		if commits[name] == "" {
			testutil.WriteFile(t, cfg.Root, name+".txt", name)
			testutil.Git(t, cfg.Root, "add", ".")
			testutil.Git(t, cfg.Root, "commit", "-q", "-m", name)
			commits[name] = testutil.Git(t, cfg.Root, "rev-parse", "HEAD")
		}
		fs.mu.Lock()
		fs.heads[repo] = commits[name]
		fs.mu.Unlock()
		if p := r.Pass(t.Context()); p.Err != nil {
			t.Fatal(p.Err)
		}
		for _, w := range work {
			w()
		}
		work = nil
	}
	pass("aaa")        // building, built
	pass("aaa")        // delivering, delivered
	failBuild = true   //
	pass("bbb")        // building, failed
	pass("bbb")        // nothing: failed at the head
	failBuild = false  //
	failDeliver = true //
	pass("ccc")        // building, built
	pass("ccc")        // delivering, failed
	cfg.Ship.When = []string{"app/**"}
	r.Config = cfg
	fs.changed = []string{"docs/x.md"}
	pass("ddd") // skipped
	evs, err := events.Read(cfg.Data)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		if e.Ticket != ship.EventKey(repo) {
			continue
		}
		got = append(got, firstWords(e.Detail, commits))
	}
	want := []string{
		"building aaa", "built aaa", "delivering aaa", "delivered aaa",
		"building bbb", "build of", "building ccc", "built ccc", "delivering ccc", "delivery of",
		"skipped ddd:",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ship events:\n%q\nwant\n%q", got, want)
	}
}

// firstWords is the first two words of a ship event's detail, each commit by its name.
func firstWords(detail string, commits map[string]string) string {
	for name, sha := range commits {
		detail = strings.ReplaceAll(detail, ship.Short(sha), name)
	}
	w := strings.Fields(strings.TrimPrefix(detail, "ship: "))
	if len(w) > 2 {
		w = w[:2]
	}
	return strings.Join(w, " ")
}

// A pass starts a merging job's preview build; a restarted reconciler finds it claimed in the job's
// preview record and starts no second build of the same head, and once it built nothing more.
func TestPassPreviewRestartStartsNoSecondBuild(t *testing.T) {
	cfg, _, head := shipProject(t)
	cfg.Ship = config.Ship{Timeout: time.Minute, Keep: 5}
	cfg.Preview = config.Preview{Build: []string{"build"}, Timeout: time.Minute}
	writeJob(t, cfg.Data, 7, ticket.Merging, "branch: rotor/00007-x")
	id := ticket.JobID(7)
	fs := &fakeShip{data: cfg.Data, previewHeads: map[int]string{7: head}}
	fs.previewStart = func(id ticket.ID, sha string, _ bool) error {
		_, err := preview.Update(cfg.Data, id, func(r *preview.Record) error {
			r.Attempt = &preview.Attempt{SHA: sha, Outcome: preview.Building, Started: time.Now()}
			return nil
		})
		return err
	}
	newR := func() *reconcile.Reconciler {
		return &reconcile.Reconciler{Config: cfg, Core: hctest.New(), Effects: &fakeEffects{}, Git: worktrees{cfg.Root}, Ship: fs}
	}
	if p := newR().Pass(t.Context()); p.Err != nil {
		t.Fatal(p.Err)
	}
	if got := fs.started(); !slices.Equal(got, []string{"preview 00007 " + head}) {
		t.Fatalf("starts = %q", got)
	}
	if p := newR().Pass(t.Context()); p.Err != nil || len(fs.started()) != 1 {
		t.Fatalf("pass after a restart: %v, starts %q", p.Err, fs.started())
	}
	if _, err := preview.Update(cfg.Data, id, func(r *preview.Record) error {
		r.Attempt.Outcome, r.Built = preview.Built, head
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if p := newR().Pass(t.Context()); p.Err != nil || len(fs.started()) != 1 {
		t.Fatalf("pass once built: %v, starts %q", p.Err, fs.started())
	}
	evs, _ := events.Read(cfg.Data)
	if !slices.ContainsFunc(evs, func(e events.Event) bool {
		return e.Ticket == "00007" && e.Detail == "preview: building "+ship.Short(head)+" (entered merging)"
	}) {
		t.Errorf("no start event in %+v", evs)
	}
}
