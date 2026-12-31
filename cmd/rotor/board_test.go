package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/lock"
	"github.com/Charg/rotor/internal/testutil"
)

const boardPR = "https://github.com/o/r/pull/7"

// boardProject is a project with a job in each section: 00001 asks a question, 00002 is in progress
// with a worker, 00003 is ready and held, 00004 a draft, 00005 done, 00006 merging, plus a
// ticket that doesn't parse. Its data directory is unclaimed.
func boardProject(t *testing.T) (repo, data string, core *hctest.Fake) {
	t.Helper()
	repo = testutil.GitRepo(t)
	data = dataDir(t, repo)
	now := time.Now().UTC().Format(time.RFC3339)
	for path, text := range map[string]string{
		"jobs/ask-00001/spec.md":            "---\nstatus: needs-input\n---\n# Ask\n",
		"jobs/ask-00001/issues/01-one.md":   "---\ntitle: One\nstatus: ready\n---\n## Question\n\nRed or blue?\n",
		"jobs/run-00002/spec.md":            "---\nstatus: in-progress\ngoal: port\n---\n# Run\n",
		"jobs/held-00003/spec.md":           "---\nstatus: ready\n---\n# Held\n",
		"jobs/draft-00004/spec.md":          "---\nstatus: draft\n---\n# Draft\n",
		"jobs/done-00005/spec.md":           "---\nstatus: done\n---\n# Done\n",
		"jobs/merge-00006/spec.md":          "---\nstatus: merging\npr: " + boardPR + "\n---\n# Merge\n",
		"jobs/draft-00004/issues/01-bad.md": "---\ntitle: [\n---\n",
		"state/reconcile/last.json":         fmt.Sprintf(`{"at":%q,"checked":%q,"waiting":[{"id":"00003","kind":"overlap","on":["00002"],"reason":"overlaps"}]}`, now, now),
	} {
		testutil.WriteFile(t, data, path, text)
	}
	core = fakeCore(t)
	if _, err := core.Run(t.Context(), hc.RunParams{Argv: []string{"agent"}, Name: "w2",
		Labels: map[string]string{hc.LabelProject: filepath.Base(data), hc.LabelJob: "00002"}}); err != nil {
		t.Fatal(err)
	}
	return repo, data, core
}

// boardRead is the document as another program reads it: ids are text.
type boardRead struct {
	Schema                       int
	Version, Project, Data, Core string
	At                           time.Time
	Reconciler                   *reconcilerJSON
	Paused                       *pausedJSON
	Limited                      *limitedJSON
	Problems                     []string
	Concerns                     int `json:"open_concerns"`
	Sections                     []struct {
		ID    string
		Count int
		Jobs  []struct {
			ID, Goal string
			Since    *time.Time
			Callout  *struct {
				Text    string
				On      *string
				Actions []string
			}
			State *stateJSON
			Held  *struct {
				Kind, Text string
				On         []string
				Since      time.Time
				Stale      bool
			}
			PRStatus *prStatusJSON `json:"pr_status"`
			Worker   *terminalJSON `json:"worker_terminal"`
			Actions  []string
		}
	}
}

func boardDoc(t *testing.T, repo string, args ...string) boardRead {
	t.Helper()
	var doc boardRead
	if err := json.Unmarshal([]byte(boardOut(t, repo, args...)), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func boardOut(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, _, err := run(t, append([]string{"-C", repo, "board", "--json"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sectionIDs(doc boardRead) string {
	var out []string
	for _, s := range doc.Sections {
		var ids []string
		for _, f := range s.Jobs {
			ids = append(ids, f.ID)
		}
		out = append(out, fmt.Sprintf("%s(%d):%s", s.ID, s.Count, strings.Join(ids, ",")))
	}
	return strings.Join(out, " ")
}

func TestBoardJSON(t *testing.T) {
	repo, data, _ := boardProject(t)
	if _, _, err := run(t, "-C", repo, "concern", "Something odd"); err != nil {
		t.Fatal(err)
	}
	doc := boardDoc(t, repo)
	if doc.Concerns != 1 {
		t.Errorf("open_concerns = %d, want 1", doc.Concerns)
	}
	if want := "needs-you(1):00001 running(2):00002,00006 queued(1):00003 drafts(1):00004 done(1):"; sectionIDs(doc) != want {
		t.Errorf("sections = %s, want %s", sectionIDs(doc), want)
	}
	if want := "needs-you(1):00001 running(2):00002,00006 queued(1):00003 drafts(1):00004 done(1):00005"; sectionIDs(boardDoc(t, repo, "--all")) != want {
		t.Errorf("sections with --all = %s", sectionIDs(boardDoc(t, repo, "--all")))
	}
	if doc.Schema != 1 || doc.Core != "up" || doc.Data != data || !filepath.IsAbs(doc.Data) || doc.Project == "" || doc.Version == "" || doc.At.IsZero() {
		t.Errorf("document = %+v", doc)
	}
	if doc.Reconciler == nil || doc.Reconciler.Stale || doc.Paused != nil || doc.Limited != nil {
		t.Errorf("reconciler %+v, paused %+v, limited %+v", doc.Reconciler, doc.Paused, doc.Limited)
	}
	if len(doc.Problems) != 1 || !strings.Contains(doc.Problems[0], "01-bad.md") {
		t.Errorf("problems = %q", doc.Problems)
	}

	ask := doc.Sections[0].Jobs[0]
	if c := ask.Callout; c == nil || c.Text != "Red or blue?" || c.On == nil || *c.On != "00001/01" || !slices.Equal(c.Actions, ask.Actions[:1]) || c.Actions[0] != "answer" {
		t.Errorf("callout = %+v, actions %v", c, ask.Actions)
	}
	running := doc.Sections[1].Jobs[0]
	if w := running.Worker; w == nil || w.Address == "" || w.Phase == "" || running.Goal != "port" || running.Callout != nil {
		t.Errorf("running job = %+v, worker %+v", running, w)
	}
	if pr := doc.Sections[1].Jobs[1].PRStatus; pr == nil || pr.URL != boardPR {
		t.Errorf("pr_status = %+v", pr)
	}
	held := doc.Sections[2].Jobs[0]
	if h := held.Held; h == nil || h.Text != "touches overlap 00002" || h.Kind != "overlap" || !slices.Equal(h.On, []string{"00002"}) || h.Stale || h.Since.IsZero() {
		t.Errorf("held = %+v", h)
	}
	if s := held.State; s == nil || s.Text != "held: touches overlap 00002" || s.Tone != "waiting" {
		t.Errorf("state = %+v", s)
	}
}

// since is the job's last move into its status, and the spec's own time when the log has none.
func TestBoardJSONSince(t *testing.T) {
	repo, data, _ := boardProject(t)
	moved := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, e := range []events.Event{
		{TS: moved, Ticket: "00002", From: "ready", To: "in-progress"},
		{TS: moved.Add(time.Hour), Ticket: "00002", Detail: "a note"},
		{TS: moved.Add(time.Minute), Ticket: "00005", From: "merging", To: "done"},
	} {
		if err := events.Append(data, e); err != nil {
			t.Fatal(err)
		}
	}
	written := time.Date(2025, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(data, "jobs/draft-00004/spec.md"), written, written); err != nil {
		t.Fatal(err)
	}
	doc := boardDoc(t, repo, "--all")
	for _, c := range []struct {
		section int
		want    time.Time
	}{{1, moved}, {3, written}, {4, moved.Add(time.Minute)}} {
		if f := doc.Sections[c.section].Jobs[0]; f.Since == nil || !f.Since.Equal(c.want) {
			t.Errorf("%s: since = %v, want %v", f.ID, f.Since, c.want)
		}
	}
}

func TestBoardJSONPausedAndLimited(t *testing.T) {
	repo, data, _ := boardProject(t)
	testutil.WriteFile(t, data, "state/paused", `{"by":"chris","at":"2026-01-02T15:04:05Z"}`)
	testutil.WriteFile(t, data, "state/limited", `{"kind":"limit","seen":"2026-01-02T15:04:05Z","lifts":"2026-01-02T18:00:00Z"}`)
	doc := boardDoc(t, repo)
	if doc.Paused == nil || doc.Paused.By != "chris" {
		t.Errorf("paused = %+v", doc.Paused)
	}
	if l := doc.Limited; l == nil || l.Text == "" || l.Lifts == nil || l.Lifts.Hour() != 18 {
		t.Errorf("limited = %+v", l)
	}
}

// Without a core the document holds what the files do.
func TestBoardJSONCoreDown(t *testing.T) {
	repo, _, core := boardProject(t)
	core.Fail("terminal.list", errors.New("gone"))
	check := func(why string) {
		t.Helper()
		doc := boardDoc(t, repo)
		if doc.Core != "down" || len(doc.Sections) != 5 || doc.Sections[0].Jobs[0].Callout == nil {
			t.Errorf("%s: core %s, sections %s", why, doc.Core, sectionIDs(doc))
		}
		if f := doc.Sections[1].Jobs[0]; f.Worker != nil || f.State != nil {
			t.Errorf("%s: worker %+v, state %+v without a core", why, f.Worker, f.State)
		}
	}
	check("list fails")
	newCore = func(context.Context) (hc.API, error) { return nil, hc.ErrNoCore }
	check("no core")
}

// It works beside a running board, and changes no file: a front end reloads on changes under the
// data directory, so a write would make it loop.
func TestBoardJSONWritesNothing(t *testing.T) {
	repo, data, _ := boardProject(t)
	files := func() string {
		var out []string
		err := filepath.WalkDir(data, func(path string, e os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := e.Info()
			if err != nil {
				return err
			}
			out = append(out, fmt.Sprintf("%s %s", path, info.ModTime()))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, "\n") + snapshot(t, data)
	}
	before := files()
	boardOut(t, repo, "--all")
	if after := files(); after != before {
		t.Errorf("rotor board --json changed the data directory:\n%s\nwant\n%s", after, before)
	}

	release, held, err := lock.Try(data)
	if err != nil || !held {
		t.Fatalf("take lock: held=%v err=%v", held, err)
	}
	defer release()
	before = files()
	boardOut(t, repo)
	if after := files(); after != before {
		t.Errorf("beside a board it changed the data directory:\n%s\nwant\n%s", after, before)
	}
}

func TestBoardAllNeedsJSON(t *testing.T) {
	repo, _, _ := boardProject(t)
	if _, _, err := run(t, "-C", repo, "board", "--all"); err == nil || !strings.Contains(err.Error(), "--json") {
		t.Errorf("err = %v", err)
	}
}

// The document is a contract with other front ends.
func TestBoardJSONFields(t *testing.T) {
	repo, data, _ := boardProject(t)
	testutil.WriteFile(t, data, "state/paused", `{"by":"chris","at":"2026-01-02T15:04:05Z"}`)
	var doc map[string]any
	if err := json.Unmarshal([]byte(boardOut(t, repo)), &doc); err != nil {
		t.Fatal(err)
	}
	keys := func(name string, v any, want string) {
		t.Helper()
		m, ok := v.(map[string]any)
		if !ok {
			t.Errorf("%s is %v, want an object", name, v)
			return
		}
		if got := strings.Join(slices.Sorted(maps.Keys(m)), " "); got != want {
			t.Errorf("%s has the fields\n  %s\nwant\n  %s\nA field removed, renamed or with a new meaning breaks the front ends reading this document: raise boardSchema. One added only needs adding here and to the command's help.", name, got, want)
		}
	}
	section := func(i int) map[string]any { return doc["sections"].([]any)[i].(map[string]any) }
	jobAt := func(sec, i int) map[string]any { return section(sec)["jobs"].([]any)[i].(map[string]any) }
	const jobFields = "actions attempts blocked_by branch callout closes derived%s held id kind merges_after path pr pr_status refs repo since slug state status tickets title worker worker_terminal worktree"
	keys("document", doc, "at core data limited open_concerns paused problems project reconciler schema sections version")
	keys("reconciler", doc["reconciler"], "checked_at stale")
	keys("paused", doc["paused"], "at by")
	keys("section", section(0), "count id jobs title")
	keys("job", jobAt(0, 0), fmt.Sprintf(jobFields, ""))
	keys("job with a goal", jobAt(1, 0), fmt.Sprintf(jobFields, " goal"))
	keys("callout", jobAt(0, 0)["callout"], "actions on text")
	keys("ticket", jobAt(0, 0)["tickets"].([]any)[0], "blocked_by feature id path slug status title touches")
	keys("state", jobAt(2, 0)["state"], "kind stale text tone")
	keys("held", jobAt(2, 0)["held"], "kind on since stale text")
	keys("pr_status", jobAt(1, 1)["pr_status"], "auto_merge name stale text tone url")
	keys("worker_terminal", jobAt(1, 0)["worker_terminal"], "address phase")
	limited, err := json.Marshal(limitedJSON{})
	if err != nil || string(limited) != `{"text":"","lifts":null}` {
		t.Errorf("limited = %s, %v", limited, err)
	}
}

// An empty project's lists are [], never null.
func TestBoardJSONEmptyLists(t *testing.T) {
	repo := testutil.GitRepo(t)
	fakeCore(t)
	out := boardOut(t, repo, "--all")
	for _, want := range []string{`"problems": []`, `"jobs": []`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %s:\n%s", want, out)
		}
	}
	if doc := boardDoc(t, repo); len(doc.Sections) != 5 || doc.Reconciler != nil {
		t.Errorf("document = %+v", doc)
	}
	// A project with jobs has a list of every kind, some of them empty.
	repo, _, _ = boardProject(t)
	out = boardOut(t, repo, "--all")
	for _, list := range []string{"actions", "tickets", "blocked_by", "merges_after", "refs", "closes", "touches", "jobs", "problems"} {
		if strings.Contains(out, fmt.Sprintf("%q: null", list)) {
			t.Errorf("%s is null", list)
		}
	}
}
