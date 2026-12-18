package action

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/app/apptest"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

// shapeEnv is a project with draft job 00007, ready job 00008 and the concern inbox 00009, a fake core and a fake app with
// the project's space open, whose transcripts are those in have.
type shapeEnv struct {
	data string
	core *hctest.Fake
	app  *apptest.Fake
	s    Shape
	have []string
}

func newShapeEnv(t *testing.T) *shapeEnv {
	t.Helper()
	data := t.TempDir()
	testutil.WriteFile(t, data, "jobs/idea-00007/spec.md", "---\nstatus: draft\n---\n# An idea\n")
	testutil.WriteFile(t, data, "jobs/go-00008/spec.md", "---\nstatus: ready\n---\n# Ready to go\n")
	testutil.WriteFile(t, data, "jobs/inbox-00009/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Concerns\n")
	e := &shapeEnv{data: data, core: hctest.New(), app: apptest.New()}
	created, err := e.app.NewSpace(t.Context(), app.NewSpace{Name: "proj", Tab: "mgmt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.SaveState(data, app.State{SpaceID: created.Space}); err != nil {
		t.Fatal(err)
	}
	e.app.NewTerminal = func(folder string, _ []string) string {
		term, err := e.core.Run(context.Background(), hc.RunParams{Cwd: folder})
		if err != nil {
			panic(err)
		}
		return term.Address
	}
	// The app shows a terminal labelled into one of its tabs.
	e.core.After("terminal.run", func(c hctest.Call) {
		p := c.Params.(hc.RunParams)
		if p.Name == "" || p.Labels[app.LabelTab] == "" {
			return
		}
		term, err := e.core.Get(context.Background(), p.Name)
		if err != nil {
			panic(err)
		}
		if err := e.app.AddTerminal(p.Labels[app.LabelTab], term.Address); err != nil {
			panic(err)
		}
	})
	cfg := config.Default("/src/proj")
	cfg.Project, cfg.Data = "proj", data
	e.s = Shape{Config: cfg, App: e.app, Core: e.core, Data: data, Transcript: func(id string) (string, error) {
		if slices.Contains(e.have, id) {
			return "/claude/" + id + ".jsonl", nil
		}
		return "", fmt.Errorf("session %s: %w", id, cost.ErrNoTranscript)
	}}
	return e
}

// shapers returns the terminal.run calls that started a shaping session.
func (e *shapeEnv) shapers() []hc.RunParams {
	var out []hc.RunParams
	for _, c := range e.core.CallsTo("terminal.run") {
		if p := c.(hc.RunParams); p.Labels[hc.LabelRole] == hc.RoleShaper {
			out = append(out, p)
		}
	}
	return out
}

func TestShapeJobStarts(t *testing.T) {
	e := newShapeEnv(t)
	res, err := ShapeJob(t.Context(), e.s, 7)
	if err != nil {
		t.Fatal(err)
	}
	if res.Focused || res.Resumed != "" || res.Headless || res.Tab == "" || res.Terminal == "" {
		t.Errorf("result %+v; want a fresh session in a tab", res)
	}
	runs := e.shapers()
	if len(runs) != 1 {
		t.Fatalf("%d shaping sessions started, want 1", len(runs))
	}
	p := runs[0]
	if !slices.Equal(p.Argv, []string{"claude"}) || p.Cwd != "/src/proj" {
		t.Errorf("argv %v in %s; want the planner's command in the main checkout", p.Argv, p.Cwd)
	}
	for k, v := range map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00007"} {
		if p.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, p.Labels[k], v)
		}
	}
	for k, v := range map[string]string{role.Env: "shaper", role.ShapingEnv: "00007", "ROTOR_JOBS": e.data + "/jobs"} {
		if p.Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, p.Env[k], v)
		}
	}
	for _, k := range []string{"ROTOR_JOB", role.ShapingRepoEnv, role.ShapingCheckoutEnv} {
		if _, ok := p.Env[k]; ok {
			t.Errorf("env sets %s: %v", k, p.Env)
		}
	}
	tabs := map[string]string{}
	for _, s := range e.app.Layout().Spaces {
		for _, tab := range s.Tabs {
			tabs[tab.ID] = tab.Name
		}
	}
	if tabs[res.Tab] != "s-00007" {
		t.Errorf("tab %s is named %q, want s-00007", res.Tab, tabs[res.Tab])
	}
	if got := e.app.Focused(); !slices.Equal(got, []string{res.Terminal}) {
		t.Errorf("focused %v, want %s", got, res.Terminal)
	}

	// Again while it runs: focused, nothing started.
	again, err := ShapeJob(t.Context(), e.s, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Focused || again.Terminal != res.Terminal {
		t.Errorf("second call %+v; want %s focused", again, res.Terminal)
	}
	if n := len(e.shapers()); n != 1 {
		t.Errorf("%d shaping sessions started, want 1", n)
	}
	if got := e.app.Focused(); len(got) != 2 || got[1] != res.Terminal {
		t.Errorf("focused %v", got)
	}
}

// A job of a project's non-primary repo is shaped in the primary repo's main checkout, where
// rotor init installs the SessionStart hook, the skills and the data directory's access entry.
func TestShapeJobNonPrimaryRepo(t *testing.T) {
	e := newShapeEnv(t)
	testutil.WriteFile(t, e.data, "jobs/api-idea-00011/spec.md", "---\nstatus: draft\nrepo: api\n---\n# An api idea\n")
	whole := config.Default("/src/app")
	whole.Project, whole.Data = "proj", e.data
	api := config.Default("/src/api")
	p := config.NewProject(whole, config.Repo{Name: "app", Config: whole}, config.Repo{Name: "api", Config: api})
	cfg, err := p.Primary().Config.ForRepo("api")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Config = cfg
	if _, err := ShapeJob(t.Context(), e.s, 11); err != nil {
		t.Fatal(err)
	}
	runs := e.shapers()
	if len(runs) != 1 {
		t.Fatalf("%d shaping sessions started, want 1", len(runs))
	}
	if runs[0].Cwd != "/src/app" {
		t.Errorf("shaping session runs in %s; want the primary repo's main checkout /src/app", runs[0].Cwd)
	}
}

// A non-primary repo's job's shaping session is told the job's repo and its checkout.
func TestShapeJobNonPrimaryRepoEnv(t *testing.T) {
	e := newShapeEnv(t)
	testutil.WriteFile(t, e.data, "jobs/api-idea-00011/spec.md", "---\nstatus: draft\nrepo: api\n---\n# An api idea\n")
	whole := config.Default("/src/app")
	whole.Project, whole.Data = "proj", e.data
	p := config.NewProject(whole, config.Repo{Name: "app", Config: whole}, config.Repo{Name: "api", Config: config.Default("/src/api")})
	cfg, err := p.Primary().Config.ForRepo("api")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Config = cfg
	if _, err := ShapeJob(t.Context(), e.s, 11); err != nil {
		t.Fatal(err)
	}
	runs := e.shapers()
	if len(runs) != 1 {
		t.Fatalf("%d shaping sessions started, want 1", len(runs))
	}
	for k, v := range map[string]string{role.ShapingEnv: "00011", role.ShapingRepoEnv: "api", role.ShapingCheckoutEnv: "/src/api"} {
		if runs[0].Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, runs[0].Env[k], v)
		}
	}
}

func TestShapeJobResumes(t *testing.T) {
	for name, c := range map[string]struct {
		have   bool
		resume []string
		argv   []string
		fresh  string
	}{
		"transcript":      {have: true, resume: config.DefaultResume, argv: []string{"claude", "--resume", "s1"}},
		"transcript gone": {resume: config.DefaultResume, argv: []string{"claude"}, fresh: "transcript is gone"},
		"no resume":       {have: true, argv: []string{"claude"}, fresh: "planner.resume isn't set"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newShapeEnv(t)
			e.s.Config.Planner.Resume = c.resume
			if c.have {
				e.have = []string{"s1"}
			}
			if _, err := role.SaveShaper(e.data, "00007", role.Record{Session: "s1"}); err != nil {
				t.Fatal(err)
			}
			// A finished shaping terminal from before is closed, not focused.
			old, err := e.core.Run(t.Context(), hc.RunParams{Labels: map[string]string{
				hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00007",
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := e.core.Finish(old.Address, 0); err != nil {
				t.Fatal(err)
			}
			res, err := ShapeJob(t.Context(), e.s, 7)
			if err != nil {
				t.Fatal(err)
			}
			runs := e.shapers()
			if len(runs) != 2 || !slices.Equal(runs[1].Argv, c.argv) {
				t.Fatalf("runs %+v; want %v", runs, c.argv)
			}
			if res.Focused || (res.Resumed != "") != (c.fresh == "") || !strings.Contains(res.Fresh, c.fresh) {
				t.Errorf("result %+v", res)
			}
			if _, err := e.core.Get(t.Context(), old.Address); err == nil {
				t.Errorf("finished shaping terminal %s kept", old.Address)
			}
		})
	}
}

func TestShapeJobHeadless(t *testing.T) {
	e := newShapeEnv(t)
	e.s.App = nil
	res, err := ShapeJob(t.Context(), e.s, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Headless || res.Tab != "" || res.Terminal == "" || !strings.Contains(res.String(), "hc attach "+res.Terminal) {
		t.Errorf("result %+v (%s); want headless", res, res)
	}
}

func TestShapeJobRefusesNonDraft(t *testing.T) {
	e := newShapeEnv(t)
	if _, err := ShapeJob(t.Context(), e.s, 8); err == nil || !strings.Contains(err.Error(), "ready") {
		t.Errorf("shaping a ready job: %v", err)
	}
	if _, err := ShapeJob(t.Context(), e.s, 9); err == nil || !strings.Contains(err.Error(), "concern inbox") {
		t.Errorf("shaping the concern inbox: %v", err)
	}
	if _, err := ShapeJob(t.Context(), e.s, 10); err == nil {
		t.Error("shaping a missing job")
	}
	if n := len(e.core.CallsTo("terminal.run")); n != 0 {
		t.Errorf("%d terminals started", n)
	}
}

// shapeSpikes adds done spike 00011 with open proposals P1 and P2, done spike 00012 whose only
// proposal is closed, done spike 00013 with no proposals/ and done feature 00014.
func shapeSpikes(t *testing.T, data string) {
	t.Helper()
	spike := "---\nstatus: done\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n"
	testutil.WriteFile(t, data, "jobs/why-00011/spec.md", spike)
	testutil.WriteFile(t, data, "jobs/why-00011/proposals/P1-a.md", "---\ntitle: A\nstatus: open\n---\n")
	testutil.WriteFile(t, data, "jobs/why-00011/proposals/P2-b.md", "---\ntitle: B\nstatus: open\n---\n")
	testutil.WriteFile(t, data, "jobs/how-00012/spec.md", spike)
	testutil.WriteFile(t, data, "jobs/how-00012/proposals/P1-a.md", "---\ntitle: A\nstatus: closed\noutcome: no\n---\n")
	testutil.WriteFile(t, data, "jobs/old-00013/spec.md", spike)
	testutil.WriteFile(t, data, "jobs/feat-00014/spec.md", "---\nstatus: done\n---\n# Feat\n")
}

func TestShapeable(t *testing.T) {
	e := newShapeEnv(t)
	shapeSpikes(t, e.data)
	for serial, want := range map[int]string{
		7:  "",
		8:  "only a draft job is shaped",
		9:  "concern inbox",
		11: "",
		12: "no open proposals",
		13: "no open proposals",
		14: "is done: only a draft job is shaped",
	} {
		f, err := job.Find(e.data, serial)
		if err != nil {
			t.Fatal(err)
		}
		err = Shapeable(f)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("Shapeable(%05d) = %v, want %q", serial, err, want)
		}
	}
}

// A done spike's triage session is a shaping session: same tab, labels and env, plus the
// proposal it starts with.
func TestShapeJobTriage(t *testing.T) {
	e := newShapeEnv(t)
	shapeSpikes(t, e.data)
	e.s.Proposal = 2
	res, err := ShapeJob(t.Context(), e.s, 11)
	if err != nil {
		t.Fatal(err)
	}
	runs := e.shapers()
	if len(runs) != 1 {
		t.Fatalf("%d shaping sessions started, want 1", len(runs))
	}
	p := runs[0]
	for k, v := range map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleShaper, hc.LabelJob: "00011"} {
		if p.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, p.Labels[k], v)
		}
	}
	for k, v := range map[string]string{role.Env: "shaper", role.ShapingEnv: "00011", role.ShapingProposalEnv: "P2"} {
		if p.Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, p.Env[k], v)
		}
	}
	tabs := map[string]string{}
	for _, s := range e.app.Layout().Spaces {
		for _, tab := range s.Tabs {
			tabs[tab.ID] = tab.Name
		}
	}
	if tabs[res.Tab] != "s-00011" {
		t.Errorf("tab %s is named %q, want s-00011", res.Tab, tabs[res.Tab])
	}

	e.s.Proposal = 5
	if _, err := ShapeJob(t.Context(), e.s, 12); err == nil || !strings.Contains(err.Error(), "no open proposals") {
		t.Errorf("triage with nothing open: %v", err)
	}
	e.s.Proposal = 3
	if _, err := ShapeJob(t.Context(), e.s, 11); err == nil || !strings.Contains(err.Error(), "no open proposal P3") {
		t.Errorf("a proposal the spike hasn't open: %v", err)
	}
	e.s.Proposal = 1
	if again, err := ShapeJob(t.Context(), e.s, 11); err != nil || !again.Focused || len(e.shapers()) != 1 {
		t.Errorf("a live triage session: %+v, %v; want it focused", again, err)
	}
	e.s.Proposal = 1
	if _, err := ShapeJob(t.Context(), e.s, 7); err == nil || !strings.Contains(err.Error(), "only for a done spike") {
		t.Errorf("--proposal on a draft: %v", err)
	}
}
