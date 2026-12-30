package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// jobProject is project() plus a spec without frontmatter for rotor-00001 and a second job
// with frontmatter.
func jobProject(t *testing.T) string {
	t.Helper()
	repo, _ := project(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/spec.md", "# rotor: spec\n\nbody\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/spec.md",
		"---\nstatus: ready\nblocked_by: [\"00001\"]\nmerges_after: [\"00003\"]\nbranch: \"rotor/00002\"\n"+
			"refs: [\"https://x.example/7\"]\ncloses: [\"https://x.example/8\", \"https://x.example/9\"]\n---\n# Next thing\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/issues/01-x.md", "---\ntitle: X\nstatus: done\n---\n")
	return repo
}

func fields(out string) []string {
	var rows []string
	for line := range strings.Lines(out) {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	return rows
}

func TestJobLs(t *testing.T) {
	repo := jobProject(t)
	out, _, err := run(t, "-C", repo, "job", "ls")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ID STATUS TICKETS SLUG BLOCKED BY",
		"00001 draft* 1/2 done rotor",
		"00002 ready 1/1 done next 00001",
	}
	if got := fields(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows = %q, want %q", got, want)
	}
}

// TestJobLsMultiRepo: a project of several repos shows each job's repo, the primary for a job
// without one, in ls, show and the JSON.
func TestJobLsMultiRepo(t *testing.T) {
	api, web, data := multiRepo(t)
	testutil.WriteFile(t, data, "jobs/one-00001/spec.md", "---\nstatus: draft\n---\n# One\n")
	testutil.WriteFile(t, data, "jobs/two-00002/spec.md", "---\nstatus: draft\nrepo: web\n---\n# Two\n")
	out, _, err := run(t, "-C", web, "job", "ls")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ID STATUS REPO TICKETS SLUG BLOCKED BY",
		"00001 draft api 0/0 done one",
		"00002 draft web 0/0 done two",
	}
	if got := fields(out); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows = %q, want %q", got, want)
	}
	if out, _, err = run(t, "-C", api, "job", "show", "00002"); err != nil || !strings.Contains(out, "repo:") || !strings.Contains(strings.Join(fields(out), "\n"), "repo: web") {
		t.Errorf("show = %q, %v", out, err)
	}
	if out, _, err = run(t, "-C", api, "job", "show", "00001", "--json"); err != nil || !strings.Contains(out, `"repo": "api"`) {
		t.Errorf("show --json = %q, %v", out, err)
	}
	// A single-repo project shows no repo.
	repo := jobProject(t)
	if out, _, err = run(t, "-C", repo, "job", "show", "00002"); err != nil || strings.Contains(out, "repo:") {
		t.Errorf("single-repo show = %q, %v", out, err)
	}
}

// TestJobReadyUnknownRepo: rotor job ready refuses a job whose repo the project lacks.
func TestJobReadyUnknownRepo(t *testing.T) {
	api, _, data := multiRepo(t)
	testutil.WriteFile(t, data, "jobs/one-00001/spec.md", "---\nstatus: draft\nrepo: mobile\n---\n# One\n")
	if _, _, err := run(t, "-C", api, "job", "ready", "00001"); err == nil || !strings.Contains(err.Error(), "repos: api, web") {
		t.Fatalf("err = %v", err)
	}
}

// rotor feature, the job command's name before the rename, is gone: rotor job is the only spelling.
func TestFeatureCommandGone(t *testing.T) {
	repo := jobProject(t)
	_, _, err := run(t, "-C", repo, "feature", "ls")
	if err == nil || !strings.Contains(err.Error(), `unknown command "feature"`) {
		t.Errorf("rotor feature ls: err = %v, want unknown command", err)
	}
}

func TestJobLsJSON(t *testing.T) {
	repo := jobProject(t)
	out, _, err := run(t, "-C", repo, "job", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(got) != 2 {
		t.Fatalf("got %d features", len(got))
	}
	if got[0]["id"] != "00001" || got[0]["status"] != "draft" || got[0]["derived"] != true || got[0]["title"] != "rotor: spec" {
		t.Errorf("first = %v", got[0])
	}
	if tk, _ := got[0]["tickets"].([]any); len(tk) != 2 {
		t.Errorf("first tickets = %v", got[0]["tickets"])
	}
	if b, _ := got[1]["blocked_by"].([]any); len(b) != 1 || b[0] != "00001" || got[1]["branch"] != "rotor/00002" {
		t.Errorf("second = %v", got[1])
	}
}

func TestJobShow(t *testing.T) {
	repo := jobProject(t)
	out, _, err := run(t, "-C", repo, "job", "show", "1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"job: 00001 rotor", "title: rotor: spec", "status: draft*", "tickets: 1/2 done",
		"00001/01 done Ticket model", "00001/02 ready State machine"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, err = run(t, "-C", repo, "job", "show", "00002", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["status"] != "ready" {
		t.Errorf("show --json = %v, %v", got, err)
	}
	if m, _ := got["merges_after"].([]any); len(m) != 1 || m[0] != "00003" {
		t.Errorf("show --json merges_after = %v", got["merges_after"])
	}
	if r, _ := got["refs"].([]any); len(r) != 1 || r[0] != "https://x.example/7" {
		t.Errorf("show --json refs = %v", got["refs"])
	}
	if c, _ := got["closes"].([]any); len(c) != 2 || c[1] != "https://x.example/9" {
		t.Errorf("show --json closes = %v", got["closes"])
	}
	out, _, err = run(t, "-C", repo, "job", "show", "2")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"blocked by: 00001", "merges after: 00003",
		"closes: https://x.example/8 https://x.example/9", "refs: https://x.example/7"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if _, _, err := run(t, "-C", repo, "job", "show", "9"); err == nil {
		t.Error("show of a missing feature succeeded")
	}
	// The goal and its creator show when set, and only then.
	if strings.Contains(out, "goal:") {
		t.Errorf("goal shown for a job without one:\n%s", out)
	}
	testutil.WriteFile(t, dataDir(t, repo), "jobs/goal-00004/spec.md", "---\nstatus: draft\ngoal: parser\ncreated_by: \"tick 3\"\n---\n# G\n")
	out, _, err = run(t, "-C", repo, "job", "show", "4")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"goal: parser", "created by: tick 3"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _, err = run(t, "-C", repo, "job", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var all []map[string]any
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatal(err)
	}
	if g := all[len(all)-1]; g["goal"] != "parser" || g["created_by"] != "tick 3" {
		t.Errorf("ls --json goal = %v", g)
	}
	if _, ok := all[0]["goal"]; ok {
		t.Errorf("ls --json has a goal for a job without one: %v", all[0])
	}
	if _, _, err := run(t, "-C", repo, "job", "show", "00001/01"); err == nil {
		t.Error("show of a ticket id succeeded")
	}
}

func TestJobFail(t *testing.T) {
	repo := jobProject(t)
	// A derived draft job can't be failed: draft → failed is in no rule.
	if _, _, err := run(t, "-C", repo, "job", "fail", "1"); err == nil {
		t.Fatal("draft → failed accepted")
	}
	spec := filepath.Join(dataDir(t, repo), "jobs/rotor-00001/spec.md")
	if data, _ := os.ReadFile(spec); string(data) != "# rotor: spec\n\nbody\n" {
		t.Errorf("rejected move rewrote spec: %q", data)
	}
	out, _, err := run(t, "-C", repo, "job", "fail", "2", "--reason", "stuck")
	if err != nil || out != "00002: ready → failed\n" {
		t.Fatalf("fail = %q, %v", out, err)
	}
	// A worker may not fail a job, not even its own.
	t.Setenv(envJob, "00002")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/spec.md", "---\nstatus: ready\n---\n# Next thing\n")
	if _, _, err := run(t, "-C", repo, "job", "fail", "2"); err == nil {
		t.Fatal("worker fail accepted")
	}
}

func TestJobPark(t *testing.T) {
	repo := jobProject(t)
	if _, _, err := run(t, "-C", repo, "job", "park", "1"); err == nil || !strings.Contains(err.Error(), "only a ready or failed job can be parked") {
		t.Fatalf("park of a draft: %v", err)
	}
	// A worker may not park a job, not even its own.
	t.Setenv(envJob, "00002")
	if _, _, err := run(t, "-C", repo, "job", "park", "2"); err == nil || !strings.Contains(err.Error(), "not worker") {
		t.Fatalf("worker park: %v", err)
	}
	t.Setenv(envJob, "")
	out, _, err := run(t, "-C", repo, "job", "park", "2")
	if err != nil || out != "00002: ready → draft\n" {
		t.Fatalf("park = %q, %v", out, err)
	}
	// A failed job rotor never dispatched parks too.
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/spec.md", "---\nstatus: failed\n---\n# Next thing\n")
	out, _, err = run(t, "-C", repo, "job", "park", "2")
	if err != nil || out != "00002: failed → draft\n" {
		t.Fatalf("park of a failed job = %q, %v", out, err)
	}
}

// retry readies a failed job and its next dispatch resumes on its branch; retry --fresh reaps it
// first, so the next dispatch cuts a fresh branch.
func TestJobRetry(t *testing.T) {
	repo, wt := readyProject(t)
	core := fakeCore(t)
	data := dataDir(t, repo)
	if _, _, err := run(t, "-C", wt, "dispatch", "00001"); err != nil {
		t.Fatal(err)
	}
	f, err := job.Find(data, 1)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, f.Worktree, "work.txt", "x\n")
	testutil.Git(t, f.Worktree, "add", "work.txt")
	testutil.Git(t, f.Worktree, "commit", "-q", "-m", "work")
	if _, _, err := run(t, "-C", wt, "job", "retry", "00001"); err == nil || !strings.Contains(err.Error(), "not failed") {
		t.Fatalf("retry of an in-progress job: %v", err)
	}
	if _, _, err := run(t, "-C", wt, "job", "fail", "00001", "--reason", "boom"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", wt, "job", "retry", "00001")
	if err != nil || out != "00001: failed → ready (0 draft tickets readied)\n" {
		t.Fatalf("retry = %q, %v", out, err)
	}
	// The old worker is still live: the resume closes it and carries on in the worktree.
	if _, _, err := run(t, "-C", wt, "dispatch", "00001"); err != nil {
		t.Fatal(err)
	}
	if term, err := core.Get(t.Context(), f.Worker); err == nil && term.Live() {
		t.Errorf("old worker %s still live", f.Worker)
	}
	resumed, err := job.Find(data, 1)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != ticket.InProgress || resumed.Worker == f.Worker || !exists(t, filepath.Join(f.Worktree, "work.txt")) {
		t.Fatalf("resumed job %s worker %q (was %q)", resumed.Status, resumed.Worker, f.Worker)
	}
	if sent := core.Sent(resumed.Worker); len(sent) != 1 || !strings.Contains(sent[0], "Why it failed: boom") {
		t.Errorf("resumed prompt = %q", sent)
	}

	if _, _, err := run(t, "-C", wt, "job", "fail", "00001", "--reason", "again"); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "-C", wt, "job", "retry", "--fresh", "00001")
	if err != nil || !strings.Contains(out, "00001: removed") || !strings.Contains(out, "00001: failed → ready") {
		t.Fatalf("retry --fresh = %q, %v", out, err)
	}
	if exists(t, f.Worktree) {
		t.Fatal("retry --fresh kept the worktree")
	}
	out, _, err = run(t, "-C", wt, "dispatch", "00001")
	if err != nil {
		t.Fatal(err)
	}
	if exists(t, filepath.Join(f.Worktree, "work.txt")) {
		t.Errorf("fresh dispatch has the old work:\n%s", out)
	}
}

func TestJobReady(t *testing.T) {
	repo := jobProject(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/rotor-00001/issues/03-draft.md", "---\ntitle: Draft\nstatus: draft\n---\nbody\n")
	out, _, err := run(t, "-C", repo, "job", "ready", "1")
	if err != nil || out != "00001: draft → ready (1 draft ticket readied)\n" {
		t.Fatalf("ready = %q, %v", out, err)
	}
	out, _, err = run(t, "-C", repo, "ticket", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"00001/01 done", "00001/02 ready", "00001/03 ready"} {
		if !strings.Contains(strings.Join(fields(out), "\n"), want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dataDir(t, repo), "jobs/rotor-00001/spec.md"))
	if !strings.HasPrefix(string(data), "---\nstatus: ready\n---\n") || !strings.HasSuffix(string(data), "\n# rotor: spec\n\nbody\n") {
		t.Errorf("spec = %q", data)
	}
	// A job naming a goal that doesn't exist is refused; once the goal exists it readies.
	testutil.WriteFile(t, dataDir(t, repo), "jobs/goal-00004/spec.md", "---\nstatus: draft\ngoal: parser\n---\n# Goal job\n")
	testutil.WriteFile(t, dataDir(t, repo), "jobs/goal-00004/issues/01-x.md", "---\ntitle: X\nstatus: draft\n---\n")
	if _, _, err := run(t, "-C", repo, "job", "ready", "4"); err == nil || !strings.Contains(err.Error(), "names goal \"parser\", which doesn't exist") {
		t.Errorf("ready with a missing goal: %v", err)
	}
	testutil.WriteFile(t, dataDir(t, repo), "goals/parser/goal.md", "---\nstatus: draft\n---\n# parser\n")
	if _, _, err := run(t, "-C", repo, "job", "ready", "4"); err != nil {
		t.Errorf("ready with its goal: %v", err)
	}
	// Already ready: refused with a clear message.
	if _, _, err := run(t, "-C", repo, "job", "ready", "2"); err == nil || !strings.Contains(err.Error(), "only a draft or failed job can be readied") {
		t.Errorf("ready of a ready feature: %v", err)
	}
	testutil.WriteFile(t, dataDir(t, repo), "jobs/inbox-00003/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Inbox\n")
	if _, _, err := run(t, "-C", repo, "job", "ready", "3"); err == nil || !strings.Contains(err.Error(), "concern inbox") {
		t.Errorf("ready of the inbox: %v", err)
	}
}

// show prints the PR's status from the merge watcher's snapshot.
func TestJobShowPRStatus(t *testing.T) {
	repo := jobProject(t)
	const pr = "https://github.com/o/r/pull/33"
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/spec.md",
		"---\nstatus: merging\npr: \""+pr+"\"\n---\n# Next thing\n")
	if _, err := merge.SavePRSnapshot(dataDir(t, repo), ticket.JobID(2), merge.PRSnapshot{
		URL: pr, State: merge.StateOpen, Mergeable: "CONFLICTING", MergeState: "DIRTY",
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "-C", repo, "job", "show", "2")
	if err != nil {
		t.Fatal(err)
	}
	if want := "pr: " + pr + " · has conflicts"; !strings.Contains(strings.Join(fields(out), "\n"), want) {
		t.Errorf("missing %q in:\n%s", want, out)
	}
	out, _, err = run(t, "-C", repo, "ticket", "show", "2/1")
	if err != nil {
		t.Fatal(err)
	}
	if want := "# pr: " + pr + " · has conflicts\n---\n"; !strings.Contains(out, want) {
		t.Errorf("ticket show lacks %q:\n%s", want, out)
	}
	// Without a snapshot, the recorded PR alone.
	if err := merge.RemovePRSnapshot(dataDir(t, repo), ticket.JobID(2)); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, "-C", repo, "job", "show", "2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, pr+"\n") {
		t.Errorf("recorded PR missing in:\n%s", out)
	}
}

// waiveProject is jobProject with job 00002 in review and a changes_requested report.
func waiveProject(t *testing.T) string {
	t.Helper()
	repo := jobProject(t)
	testutil.WriteFile(t, dataDir(t, repo), "jobs/next-00002/spec.md", "---\nstatus: review\nbranch: \"rotor/00002\"\n---\n# Next thing\n")
	testutil.WriteFile(t, dataDir(t, repo), "state/reports/00002.json", `{"verdict": "changes_requested", "sha": "abc", "round": 1,
"reviewers": [], "findings": [{"id": "B1", "severity": "blocking", "title": "Off by one", "evidence": "x"}]}`)
	return repo
}

func TestJobWaive(t *testing.T) {
	noCore(t)
	repo := waiveProject(t)
	if _, _, err := run(t, "-C", repo, "job", "waive", "2"); err == nil || !strings.Contains(err.Error(), "--reason is required") {
		t.Fatalf("no reason: err = %v", err)
	}
	out, stderr, err := run(t, "-C", repo, "job", "waive", "2", "--reason", "bounded by the caller")
	if err != nil || out != "00002: review → merging (review waived, 1 blocking finding)\n" {
		t.Fatalf("waive = %q, %v", out, err)
	}
	if !strings.Contains(stderr, "review agents not stopped") {
		t.Errorf("stderr = %q", stderr)
	}
	evs, err := events.Read(dataDir(t, repo))
	if err != nil || len(evs) != 1 || evs[0].Detail != "waived: bounded by the caller" || evs[0].Actor != "human" {
		t.Errorf("events = %+v, %v", evs, err)
	}
	// Merging now: a second waive is refused.
	if _, _, err := run(t, "-C", repo, "job", "waive", "2", "--reason", "again"); err == nil {
		t.Error("waive of a merging job accepted")
	}
}

// Only a person waives: mgmt, the planner, a director's tick and workers are refused, and
// nothing changes.
func TestJobWaiveRefusesAgents(t *testing.T) {
	noCore(t)
	for name, env := range map[string][2]string{
		"mgmt": {role.Env, "mgmt"}, "director": {role.Env, role.Director}, "worker": {envJob, "00002"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := waiveProject(t)
			spec := filepath.Join(dataDir(t, repo), "jobs/next-00002/spec.md")
			before, _ := os.ReadFile(spec)
			report, _ := os.ReadFile(filepath.Join(dataDir(t, repo), "state/reports/00002.json"))
			t.Setenv(env[0], env[1])
			if name == "director" {
				t.Setenv(role.GoalEnv, "port")
				t.Setenv(role.TickEnv, "3")
			}
			_, _, err := run(t, "-C", repo, "job", "waive", "2", "--reason", "trust me")
			if err == nil || !strings.Contains(err.Error(), "only a person may waive review") {
				t.Fatalf("err = %v", err)
			}
			if after, _ := os.ReadFile(spec); string(after) != string(before) {
				t.Errorf("spec changed: %q", after)
			}
			if after, _ := os.ReadFile(filepath.Join(dataDir(t, repo), "state/reports/00002.json")); string(after) != string(report) {
				t.Errorf("report changed: %q", after)
			}
			if evs, _ := events.Read(dataDir(t, repo)); len(evs) != 0 {
				t.Errorf("events = %+v", evs)
			}
		})
	}
}

// Submitting a spike checks its result's ## Conclusion and its proposals before grading.
func TestJobSubmitSpikeChecksProposals(t *testing.T) {
	repo := testutil.GitRepo(t)
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/ask-00001/spec.md",
		"---\nstatus: in-progress\nkind: spike\nbranch: \"ask\"\n---\n# Ask\n\n## Questions\n\n1. Can we?\n")
	t.Setenv(envJob, "00001")
	testutil.WriteFile(t, data, "state/results/00001.md", "# Report\n\n## Answers\n\nYes.\n")
	if _, _, err := run(t, "-C", repo, "job", "submit"); err == nil || !strings.Contains(err.Error(), `has no "## Conclusion" section`) {
		t.Errorf("submit without a conclusion: err = %v", err)
	}
	testutil.WriteFile(t, data, "state/results/00001.md", "# Report\n\n## Conclusion\n\nYes, in two steps.\n")
	testutil.WriteFile(t, data, "state/proposals/00001/P1-first.md", "---\ntitle: First\n---\n")
	testutil.WriteFile(t, data, "state/proposals/00001/P2-second.md", "---\ntitle: Second\nkind: bug\nafter: [P3]\n---\n")
	_, _, err := run(t, "-C", repo, "job", "submit")
	if err == nil || !strings.Contains(err.Error(), "proposal P2-second.md: after names P3, which is not a proposal of this spike") {
		t.Errorf("submit with a dangling after: err = %v", err)
	}
	if strings.Contains(fmt.Sprint(err), "Conclusion") {
		t.Errorf("conclusion reported missing: %v", err)
	}
	testutil.WriteFile(t, data, "state/proposals/00001/P2-second.md", "---\ntitle: Second\nkind: bug\nafter: [P1]\n---\n")
	out, _, err := run(t, "-C", repo, "job", "submit")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00001: in-progress → grading" {
		t.Errorf("out = %q", out)
	}
}

// A spike with a conclusion and no proposals at all submits.
func TestJobSubmitSpikeNoProposals(t *testing.T) {
	repo := testutil.GitRepo(t)
	data := dataDir(t, repo)
	testutil.WriteFile(t, data, "jobs/ask-00001/spec.md",
		"---\nstatus: in-progress\nkind: spike\nbranch: \"ask\"\n---\n# Ask\n\n## Questions\n\n1. Can we?\n")
	t.Setenv(envJob, "00001")
	testutil.WriteFile(t, data, "state/results/00001.md", "## Conclusion\n\nNo: nothing to do.\n")
	if _, _, err := run(t, "-C", repo, "job", "submit"); err != nil {
		t.Fatal(err)
	}
}
