package reconcile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

var now = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

func cfg(maxWorkers int) config.Config {
	c := config.Default("/repo")
	c.Project, c.MaxWorkers = "proj", maxWorkers
	return c
}

func fid(serial int) ticket.ID { return ticket.JobID(serial) }

// ftk is ticket <serial>/<n> in status with optional extra frontmatter lines.
func ftk(t *testing.T, serial, n int, status ticket.Status, extra ...string) *ticket.Ticket {
	t.Helper()
	data := fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n%s\n---\nbody\n", n, status, strings.Join(extra, "\n"))
	path := fmt.Sprintf("/repo/jobs/f-%05d/issues/%02d-t%d.md", serial, n, n)
	tt, err := ticket.Parse(ticket.ID{Job: serial, Number: n}, "f", fmt.Sprintf("t%d", n), path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

// ft is job <serial> with spec frontmatter (no frontmatter at all when status is "") and its
// tickets.
func ft(t *testing.T, serial int, status ticket.Status, frontmatter string, tickets ...*ticket.Ticket) *job.Job {
	t.Helper()
	data := "# F\n"
	if status != "" {
		data = fmt.Sprintf("---\nstatus: %s\n%s\n---\n# F\n", status, frontmatter)
	}
	f, err := job.Parse(serial, "f", "/repo/jobs/f", "/repo/jobs/f/spec.md", []byte(data), tickets)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// touching is job serial in status with one done ticket that touches the given globs (a
// comma-separated YAML list body, "" for none).
func touching(t *testing.T, serial int, status ticket.Status, frontmatter, touches string) *job.Job {
	t.Helper()
	return ft(t, serial, status, frontmatter, ftk(t, serial, 1, ticket.Done, "touches: ["+touches+"]"))
}

// twoRepos is a State with jobs fs in project "proj" of repos "api" (primary) and "web".
func twoRepos(maxWorkers int, fs ...*job.Job) State {
	c := cfg(maxWorkers)
	web := config.Default("/web")
	p := config.NewProject(c, config.Repo{Name: "api", Config: c}, config.Repo{Name: "web", Config: web})
	return State{Config: p.Primary().Config, Jobs: fs, Now: now}
}

// fstate is a State with jobs fs.
func fstate(maxWorkers int, fs ...*job.Job) State {
	return State{Config: cfg(maxWorkers), Jobs: fs, Now: now}
}

// alive adds a live, unlabelled terminal at each of addrs, the recorded workers' addresses.
func alive(s State, addrs ...string) State {
	for _, a := range addrs {
		s.Terminals = append(s.Terminals, hc.Terminal{Address: a, State: hc.StateLive})
	}
	return s
}

// jobWorker is a terminal labelled as job serial's worker.
func jobWorker(addr string, serial int, live bool) hc.Terminal {
	term := hc.Terminal{Address: addr, State: hc.StateLive, Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleWorker, hc.LabelJob: job.FormatSerial(serial),
	}}
	if !live {
		code := 1
		term.State, term.ExitCode, term.Reason = hc.StateFinished, &code, "exited"
	}
	return term
}

// jobGrader is a terminal labelled as the grader of ticket n of job serial.
func jobGrader(addr string, serial, n int, phase string) hc.Terminal {
	term := hc.Terminal{Address: addr, State: hc.StateLive, Labels: map[string]string{
		hc.LabelProject: "proj", hc.LabelRole: hc.RoleGrader, hc.LabelJob: job.FormatSerial(serial),
		hc.LabelGrades: ticket.ID{Job: serial, Number: n}.String(),
	}}
	switch phase {
	case "working":
		term.Status = &hc.Status{State: hc.StatusWorking}
	case "blocked":
		term.Status = &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission}
	case "idle":
		term.Status = &hc.Status{State: hc.StatusIdle}
	case "exited":
		code := 0
		term.State, term.ExitCode, term.Reason = hc.StateFinished, &code, "exited"
	}
	return term
}

func TestPlan(t *testing.T) {
	ready := func(t *testing.T, serial int, frontmatter string, touches string) *job.Job {
		return ft(t, serial, ticket.Ready, frontmatter,
			ftk(t, serial, 1, ticket.Done, "touches: ["+touches+"]"),
			ftk(t, serial, 2, ticket.Ready, `blocked_by: ["01"]`),
		)
	}
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  []string // "kind <id>"
		wait  []string // a substring of "<kind>: <id> <reason>"
	}{
		{
			name: "core unavailable: no actions at all",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.CoreErr = errors.New("down")
				return s
			},
		},
		{
			name: "a ready feature dispatches as a whole; its tickets don't dispatch one by one",
			state: func(t *testing.T) State {
				return fstate(3, ready(t, 1, "", ""))
			},
			want: []string{"dispatch 00001"},
		},
		{
			name: "the inbox and draft, needs-input, failed or done features are not dispatched",
			state: func(t *testing.T) State {
				return fstate(3,
					ft(t, 1, ticket.Ready, "kind: inbox", ftk(t, 1, 1, ticket.Draft)),
					ft(t, 2, ticket.Draft, ""),
					ft(t, 3, ticket.Done, ""),
					ft(t, 4, ticket.Failed, ""),
					ft(t, 5, ticket.NeedsInput, ""),
				)
			},
		},
		{
			name: "ready tickets of a feature that is not ready are never dispatched",
			state: func(t *testing.T) State {
				return fstate(5,
					ft(t, 1, ticket.Draft, "", ftk(t, 1, 1, ticket.Ready), ftk(t, 1, 2, ticket.Draft)),
					ft(t, 2, "", "", ftk(t, 2, 1, ticket.Done), ftk(t, 2, 2, ticket.Ready, `blocked_by: ["01"]`)),
					ft(t, 3, ticket.Failed, "", ftk(t, 3, 1, ticket.Ready)),
				)
			},
		},
		{
			name: "ready features dispatch in the order they arrive (sorted by serial)",
			state: func(t *testing.T) State {
				return fstate(3, ready(t, 3, "", ""), ready(t, 1, "", ""), ready(t, 2, "", ""))
			},
			want: []string{"dispatch 00003", "dispatch 00001", "dispatch 00002"},
		},

		// Blockers.
		{
			name: "blocked features wait until every blocking feature is done",
			state: func(t *testing.T) State {
				return fstate(5,
					ft(t, 1, ticket.Done, ""),
					ft(t, 2, ticket.Merging, `worker: "w2"`),
					ready(t, 3, `blocked_by: ["00001"]`, ""),
					ready(t, 4, `blocked_by: ["00001", "00002"]`, ""),
					ready(t, 5, `blocked_by: ["00009"]`, ""), // missing
				)
			},
			want: []string{"dispatch 00003"},
		},
		{
			name: "a dependent of a superseded job waits until all its replacements are done",
			state: func(t *testing.T) State {
				return fstate(5,
					ft(t, 1, ticket.Superseded, `superseded_by: ["00002", "00003"]`),
					ft(t, 2, ticket.Done, ""),
					ft(t, 3, ticket.Merging, `worker: "w3"`),
					ready(t, 4, `blocked_by: ["00001"]`, ""),
					ft(t, 5, ticket.Superseded, ""), // no replacements: never resolves
					ready(t, 6, `blocked_by: ["00005"]`, ""),
				)
			},
		},
		{
			name: "a dependent of a superseded job dispatches once its replacements are done, transitively",
			state: func(t *testing.T) State {
				return fstate(5,
					ft(t, 1, ticket.Superseded, `superseded_by: ["00002", "00003"]`),
					ft(t, 2, ticket.Done, ""),
					ft(t, 3, ticket.Superseded, `superseded_by: ["00005"]`),
					ready(t, 4, `blocked_by: ["00001"]`, ""),
					ft(t, 5, ticket.Done, ""),
				)
			},
			want: []string{"dispatch 00004"},
		},

		// Concurrency cap.
		{
			name: "max_workers caps dispatch, and each dispatch takes a slot",
			state: func(t *testing.T) State {
				return fstate(2, ready(t, 1, "", ""), ready(t, 2, "", ""), ready(t, 3, "", ""))
			},
			want: []string{"dispatch 00001", "dispatch 00002"},
			wait: []string{"00003 max_workers (2) reached"},
		},
		{
			name: "every active status counts against the cap",
			state: func(t *testing.T) State {
				return alive(fstate(4,
					ft(t, 1, ticket.InProgress, `worker: "w1"`),
					ft(t, 2, ticket.NeedsInput, `worker: "w2"`),
					ft(t, 3, ticket.Grading, `worker: "w3"`),
					ft(t, 4, ticket.Merging, `worker: "w4"`),
					ready(t, 5, "", ""),
				), "w1")
			},
			wait: []string{"00005 max_workers (4) reached"},
		},
		{
			name: "done and failed features free their slot",
			state: func(t *testing.T) State {
				return fstate(1, ft(t, 1, ticket.Done, ""), ft(t, 2, ticket.Failed, ""), ready(t, 3, "", ""))
			},
			want: []string{"dispatch 00003"},
		},

		// Touches overlap.
		{
			name: "a feature whose tickets' touches overlap an active feature waits",
			state: func(t *testing.T) State {
				return alive(fstate(5,
					ft(t, 1, ticket.InProgress, `worker: "w1"`, ftk(t, 1, 1, ticket.Ready, `touches: ["internal/tui/**"]`)),
					ready(t, 2, "", `"b", "internal/tui/view.go"`),
					ready(t, 3, "", `"internal/**/*_test.go"`), // glob vs glob
					ready(t, 4, "", `"internal/dispatch/**", "cmd/rotor/*.go"`),
				), "w1")
			},
			want: []string{"dispatch 00004"},
			wait: []string{"00002 touches overlap 00001", "00003 touches overlap 00001"},
		},
		{
			name: "features dispatched in the same pass count as active",
			state: func(t *testing.T) State {
				return fstate(5,
					ready(t, 1, "", `"cmd/rotor/*.go"`),
					ready(t, 2, "", `"cmd/*/main.go"`),
					ready(t, 3, "", `"docs/**"`),
				)
			},
			want: []string{"dispatch 00001", "dispatch 00003"},
			wait: []string{"00002 touches overlap 00001"},
		},
		{
			name: "no touches declares nothing and overlaps nothing",
			state: func(t *testing.T) State {
				return alive(fstate(5,
					touching(t, 1, ticket.InProgress, `worker: "w1"`, `"**"`),
					ready(t, 2, "", ""),
				), "w1")
			},
			want: []string{"dispatch 00002"},
		},
		{
			name: "touches overlap only within a repo",
			state: func(t *testing.T) State {
				return twoRepos(5,
					ready(t, 1, "", `"internal/**"`),
					ready(t, 2, "repo: web", `"internal/**"`),
					ready(t, 3, "repo: api", `"internal/tui/**"`),
					ready(t, 4, "repo: web", `"internal/x.go"`),
				)
			},
			want: []string{"dispatch 00001", "dispatch 00002"},
			wait: []string{"00003 touches overlap 00001", "00004 touches overlap 00002"},
		},
		{
			name: "jobs sharing only shared_touches entries both dispatch",
			state: func(t *testing.T) State {
				s := fstate(5,
					ready(t, 1, "", `"internal/a/**", "repoconfig.go", "docs/repo-config.md"`),
					ready(t, 2, "", `"internal/b/**", "repoconfig.go", "docs/*.md"`),
				)
				s.Config.SharedTouches = []string{"repoconfig.go", "docs/*.md"}
				return s
			},
			want: []string{"dispatch 00001", "dispatch 00002"},
		},
		{
			name: "a broader glob over a shared path still holds",
			state: func(t *testing.T) State {
				s := fstate(5,
					ready(t, 1, "", `"internal/a/**", "internal/repoconfig/**"`),
					ready(t, 2, "", `"internal/repoconfig/repoconfig.go", "internal/repoconfig/**"`),
					ready(t, 3, "", `"internal/repoconfig/repoconfig.go"`),
				)
				s.Config.SharedTouches = []string{"internal/repoconfig/repoconfig.go"}
				return s
			},
			want: []string{"dispatch 00001", "dispatch 00003"},
			wait: []string{"00002 touches overlap 00001"},
		},
		{
			name: "shared_touches apply only in their own repo",
			state: func(t *testing.T) State {
				c := cfg(5)
				c.SharedTouches = []string{"repoconfig.go"}
				web := config.Default("/web")
				p := config.NewProject(c, config.Repo{Name: "api", Config: c}, config.Repo{Name: "web", Config: web})
				return State{Config: p.Primary().Config, Now: now, Jobs: []*job.Job{
					ready(t, 1, "", `"repoconfig.go"`),
					ready(t, 2, "repo: api", `"repoconfig.go"`),
					ready(t, 3, "repo: web", `"repoconfig.go"`),
					ready(t, 4, "repo: web", `"repoconfig.go"`),
				}}
			},
			want: []string{"dispatch 00001", "dispatch 00002", "dispatch 00003"},
			wait: []string{"00004 touches overlap 00003"},
		},
		{
			name: "max_workers counts workers in every repo",
			state: func(t *testing.T) State {
				return alive(twoRepos(2,
					touching(t, 1, ticket.InProgress, "worker: \"w1\"\nrepo: web", ""),
					ready(t, 2, "", `"a"`),
					ready(t, 3, "repo: web", `"b"`),
				), "w1")
			},
			want: []string{"dispatch 00002"},
			wait: []string{"00003 max_workers (2) reached"},
		},
		{
			name: "a done feature's touches don't block",
			state: func(t *testing.T) State {
				return fstate(5, touching(t, 1, ticket.Done, "", `"**"`), ready(t, 2, "", `"a"`))
			},
			want: []string{"dispatch 00002"},
		},

		// Leftovers.
		{
			name: "restart mid-dispatch: a ready feature whose worker already started waits, no second worker",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""), ready(t, 2, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				s.Worktrees = []string{"/repo-wt/00002"}
				s.Git = map[ticket.ID]GitFacts{fid(2): {Branch: "rotor/00002-f", Dirty: true}}
				return s
			},
			wait: []string{
				"leftover: 00001 old worker w1 live: reap it, or fail and retry to resume",
				"leftover: 00002 worktree has uncommitted changes: reap it, or fail and retry to resume",
			},
		},
		{
			name: "the 00004 case: a ready feature's exited worker is reaped, not waited on",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false)}
				return s
			},
			want: []string{"reap 00001"},
		},
		{
			name: "a clean worktree on a branch with no commits of its own is reaped",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f"}}
				return s
			},
			want: []string{"reap 00001"},
		},
		{
			name: "commits on the branch wait for a person",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false)}
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Commits: 3}}
				return s
			},
			wait: []string{"leftover: 00001 branch has 3 commits: reap it (backed up), or fail and retry to resume"},
		},
		{
			name: "commits on a branch whose worktree is gone wait too: reaping deletes the branch",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false)}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Commits: 2}}
				return s
			},
			wait: []string{"leftover: 00001 branch has 2 commits: reap it (backed up), or fail and retry to resume"},
		},
		{
			name: "git that can't tell is unsafe",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Err: "boom"}}
				return s
			},
			wait: []string{"leftover: 00001 git can't tell: boom: reap it, or fail and retry to resume"},
		},
		// Retries.
		{
			name: "a retried job resumes on its own leftovers: live worker, worktree, branch with commits",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true), jobGrader("g1", 1, 1, "idle")}
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Reviews = map[ticket.ID][]string{fid(1): {"/repo-wt/proj-00001-review-tests"}}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Dirty: true, Commits: 3}}
				s.Retries = map[ticket.ID]bool{fid(1): true}
				return s
			},
			want: []string{"dispatch 00001 resume"},
		},
		{
			name: "the same leftovers on a job readied some other way hold it",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Dirty: true, Commits: 3}}
				s.Retries = map[ticket.ID]bool{fid(2): true}
				return s
			},
			wait: []string{"leftover: 00001"},
		},
		{
			name: "a retried job with no leftovers resumes too: the dispatcher starts over when its branch is gone",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Retries = map[ticket.ID]bool{fid(1): true}
				return s
			},
			want: []string{"dispatch 00001 resume"},
		},
		{
			name: "a retried job whose branch is gone is held by its live leftovers as any job",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				s.Git = map[ticket.ID]GitFacts{fid(1): {}}
				s.Retries = map[ticket.ID]bool{fid(1): true}
				return s
			},
			wait: []string{"leftover: 00001"},
		},
		{
			name: "a retried job is still held by overlap and max_workers",
			state: func(t *testing.T) State {
				s := alive(fstate(2, touching(t, 1, ticket.InProgress, `worker: "w1"`, `"a/**"`),
					ready(t, 2, "", `"a/x.go"`), ready(t, 3, "", `"b"`), ready(t, 4, "", `"c"`)), "w1")
				s.Retries = map[ticket.ID]bool{fid(2): true, fid(3): true, fid(4): true}
				return s
			},
			want: []string{"dispatch 00003 resume"},
			wait: []string{"overlap: 00002 touches overlap 00001", "max-workers: 00004"},
		},
		{
			name: "a retried job is still held by backoff",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Retries = map[ticket.ID]bool{fid(1): true}
				s.Backoff = map[ticket.ID]time.Time{fid(1): now.Add(time.Minute)}
				return s
			},
			wait: []string{"backoff: 00001 dispatch failed"},
		},
		{
			name: "a retried job is still held by a pause",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Commits: 1}}
				s.Retries = map[ticket.ID]bool{fid(1): true}
				s.Paused = true
				return s
			},
			wait: []string{"paused: 00001"},
		},
		{
			name: "only ready features' leftovers are reaped on their own: a failed feature's are kept to look at",
			state: func(t *testing.T) State {
				s := fstate(3, ft(t, 1, ticket.Failed, ""), ft(t, 2, ticket.Draft, ""))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false), jobWorker("w2", 2, false)}
				return s
			},
		},

		// Dead workers.
		{
			name: "an in-progress feature with a live worker: nothing to do",
			state: func(t *testing.T) State {
				s := fstate(3, ft(t, 1, ticket.InProgress, `worker: "w1"`))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				return s
			},
		},
		{
			name: "a dead feature worker is redispatched once, then the feature fails",
			state: func(t *testing.T) State {
				s := fstate(3,
					ft(t, 1, ticket.InProgress, `worker: "w1"`),
					ft(t, 2, ticket.InProgress, `worker: "w2"`),
					ft(t, 3, ticket.InProgress, ""),
				)
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false)}
				s.Redispatches = map[ticket.ID]int{fid(2): 1}
				return s
			},
			want: []string{"redispatch 00001", "fail 00002", "redispatch 00003"},
		},
		{
			name: "a live replacement next to the dead worker is alive",
			state: func(t *testing.T) State {
				s := fstate(3, ft(t, 1, ticket.InProgress, `worker: "w2"`))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false), jobWorker("w2", 1, true)}
				return s
			},
		},
		{
			name: "only in-progress workers are watched",
			state: func(t *testing.T) State {
				return fstate(3, ft(t, 1, ticket.NeedsInput, `worker: "w1"`), ft(t, 2, ticket.Merging, `worker: "w2"`))
			},
		},
		{
			name: "a grader is not the worker",
			state: func(t *testing.T) State {
				s := fstate(3, ft(t, 1, ticket.InProgress, `worker: "w1"`, ftk(t, 1, 1, ticket.Done)))
				s.Terminals = []hc.Terminal{jobGrader("g1", 1, 1, "working")}
				return s
			},
			want: []string{"redispatch 00001"},
		},
		{
			name: "dead worker redispatch doesn't take a new slot",
			state: func(t *testing.T) State {
				return fstate(1, ft(t, 1, ticket.InProgress, `worker: "w1"`), ready(t, 2, "", ""))
			},
			want: []string{"redispatch 00001"},
			wait: []string{"00002 max_workers (1) reached"},
		},

		// Hooks.
		{
			name: "grade and merge hooks absent: not planned",
			state: func(t *testing.T) State {
				return alive(fstate(3, ft(t, 1, ticket.Grading, `worker: "w1"`), ft(t, 2, ticket.Merging, `worker: "w2"`)), "w1", "w2")
			},
		},
		{
			name: "local merge policy: merge watched too (it announces the wait for a local merge)",
			state: func(t *testing.T) State {
				s := fstate(3, ft(t, 1, ticket.Merging, ""))
				s.Config.MergePolicy = config.MergeLocal
				s.Merging = true
				return s
			},
			want: []string{"watch-merge 00001"},
		},

		// Order and backoff.
		{
			name: "pass order: reap, merge, grade, dead workers, dispatch",
			state: func(t *testing.T) State {
				s := fstate(9,
					ready(t, 1, "", ""),
					ft(t, 2, ticket.InProgress, ""),
					ft(t, 3, ticket.Grading, ""),
					ft(t, 4, ticket.Merging, ""),
					ft(t, 5, ticket.Done, `worker: "w5"`),
				)
				s.Grading, s.Merging = true, true
				s.Terminals = []hc.Terminal{jobWorker("w5", 5, false)}
				return s
			},
			want: []string{"reap 00005", "watch-merge 00004", "grade 00003", "redispatch 00002", "dispatch 00001"},
		},
		{
			name: "a failed action backs off until its time",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, "", ""), ready(t, 2, "", ""), ready(t, 3, "", ""))
				s.Backoff = map[ticket.ID]time.Time{fid(1): now.Add(time.Minute), fid(2): now.Add(-time.Second)}
				return s
			},
			want: []string{"dispatch 00002", "dispatch 00003"},
			wait: []string{"00001 dispatch failed; retrying at 15:05:05"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.state(t)
			s.Config.WorktreeRoot = "/repo-wt"
			d := Decide(s)
			got := render(d.Actions)
			if want := append([]string{}, tt.want...); !slices.Equal(got, want) {
				t.Errorf("actions = %q, want %q", got, want)
			}
			if plan := render(Plan(s)); !slices.Equal(plan, got) {
				t.Errorf("Plan = %q, Decide = %q", plan, got)
			}
			var waits []string
			for _, w := range d.Waiting {
				waits = append(waits, string(w.Kind)+": "+w.String())
			}
			for _, w := range tt.wait {
				if !slices.ContainsFunc(waits, func(got string) bool { return strings.Contains(got, w) }) {
					t.Errorf("waiting = %q, want one containing %q", waits, w)
				}
			}
			if len(waits) != len(tt.wait) {
				t.Errorf("waiting = %q, want %d", waits, len(tt.wait))
			}
		})
	}
}

// render shows actions as "kind <id>" for compact comparison.
func render(as []Action) []string {
	out := []string{}
	for _, a := range as {
		s := fmt.Sprintf("%s %s", a.Kind, a.ID)
		if a.Resume {
			s += " resume"
		}
		out = append(out, s)
	}
	return out
}

func TestPlanReasons(t *testing.T) {
	s := fstate(3,
		ft(t, 1, ticket.InProgress, `worker: "w1"`),
		ft(t, 2, ticket.InProgress, `worker: "w2"`),
		ft(t, 3, ticket.InProgress, ""),
	)
	s.Terminals = []hc.Terminal{jobWorker("w2", 2, false)}
	s.Redispatches = map[ticket.ID]int{fid(2): 1}
	got := Plan(s)
	want := []Action{
		{Kind: Redispatch, ID: fid(1), Reason: "worker w1 is gone"},
		{Kind: Fail, ID: fid(2), Reason: "worker w2 exited 1 (exited) after 1 redispatch"},
		{Kind: Redispatch, ID: fid(3), Reason: "no worker"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Plan = %v\nwant %v", got, want)
	}
}

func TestRedispatches(t *testing.T) {
	ev := func(id, from, to string, actor ticket.Actor, detail string) events.Event {
		return events.Event{Ticket: id, From: from, To: to, Actor: string(actor), Detail: detail}
	}
	rotor, human := ticket.Rotor, ticket.Human
	got := Redispatches([]events.Event{
		ev("00003", "ready", "in-progress", rotor, "worker w1"),
		ev("00003", "in-progress", "in-progress", rotor, "redispatch: worker w1 is gone; worker w2"),
		ev("00004", "ready", "in-progress", rotor, "worker w3"),
		ev("00004", "in-progress", "in-progress", rotor, "redispatch: x; worker w4"),
		ev("00004", "in-progress", "failed", rotor, "died"),
		ev("00004", "failed", "ready", human, ""),
		ev("00004", "ready", "in-progress", rotor, "worker w5"),        // retried: starts over
		ev("00005", "in-progress", "in-progress", human, "redispatch"), // only rotor's count
		ev("00005", "ready", "in-progress", rotor, "worker w6"),
		ev("00005", "in-progress", "in-progress", rotor, "something else"),
		ev("00006/01", "in-progress", "in-progress", rotor, "redispatch: x"), // a ticket, not a feature
		ev("garbage", "in-progress", "in-progress", rotor, "redispatch"),
	})
	if len(got) != 1 || got[fid(3)] != 1 {
		t.Errorf("Redispatches = %v, want only 00003: 1", got)
	}
}

// A leftover hold's reason names the first unsafe leftover and the fix; Left lists them all.
func TestLeftoverHoldReasons(t *testing.T) {
	grader := jobGrader("g1", 1, 1, "idle")
	tests := []struct {
		name         string
		left         func(s *State)
		reason, rest string
	}{
		{
			name: "live terminal",
			left: func(s *State) {
				s.Terminals = []hc.Terminal{jobWorker("t29j", 1, false), grader}
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f"}}
			},
			reason: "old grader g1 live: reap it, or fail and retry to resume",
			rest:   "terminal t29j, terminal g1, worktree /repo-wt/00001, branch rotor/00001-f; unsafe: terminal g1 is live",
		},
		{
			name: "dirty worktree",
			left: func(s *State) {
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Dirty: true}}
			},
			reason: "worktree has uncommitted changes: reap it, or fail and retry to resume",
			rest:   "worktree /repo-wt/00001, branch rotor/00001-f; unsafe: worktree has uncommitted changes",
		},
		{
			name: "branch with commits",
			left: func(s *State) {
				s.Terminals = []hc.Terminal{jobWorker("t29j", 1, false)}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Commits: 3}}
			},
			reason: "branch has 3 commits: reap it (backed up), or fail and retry to resume",
			rest:   "terminal t29j, branch rotor/00001-f; unsafe: branch has 3 commits",
		},
		{
			name: "live worker and commits",
			left: func(s *State) {
				s.Terminals = []hc.Terminal{jobWorker("t29j", 1, true)}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Branch: "rotor/00001-f", Commits: 1}}
			},
			reason: "old worker t29j live: reap it (backed up), or fail and retry to resume",
			rest:   "terminal t29j, branch rotor/00001-f; unsafe: terminal t29j is live, branch has 1 commit",
		},
		{
			name: "git error",
			left: func(s *State) {
				s.Worktrees = []string{"/repo-wt/00001"}
				s.Git = map[ticket.ID]GitFacts{fid(1): {Err: "boom"}}
			},
			reason: "git can't tell: boom: reap it, or fail and retry to resume",
			rest:   "worktree /repo-wt/00001; unsafe: git: boom",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := fstate(3, ft(t, 1, ticket.Ready, ""))
			s.Config.WorktreeRoot = "/repo-wt"
			tt.left(&s)
			d := Decide(s)
			if len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitLeftover {
				t.Fatalf("waiting = %+v", d.Waiting)
			}
			w := d.Waiting[0]
			if got := strings.Join(w.Left, ", ") + "; unsafe: " + strings.Join(w.Unsafe, ", "); w.Reason != tt.reason || got != tt.rest {
				t.Errorf("reason %q\nwant   %q\nleft %q\nwant %q", w.Reason, tt.reason, got, tt.rest)
			}
		})
	}
}

func TestRetries(t *testing.T) {
	ev := func(id, from, to string) events.Event {
		return events.Event{Ticket: id, From: from, To: to, Actor: string(ticket.Human)}
	}
	got := Retries([]events.Event{
		ev("00001", "in-progress", "failed"),
		ev("00001", "failed", "ready"), // retried
		ev("00002", "failed", "ready"),
		ev("00002", "ready", "in-progress"),
		ev("00002", "in-progress", "failed"),
		ev("00002", "failed", "ready"), // retried again, still ready after a failed resume
		ev("00002", "ready", "ready"),
		ev("00003", "failed", "ready"),
		ev("00003", "ready", "draft"),
		ev("00003", "draft", "ready"), // readied from draft: not a retry
		ev("00004", "draft", "ready"),
		ev("00005/01", "failed", "ready"), // a ticket's move
		ev("garbage", "failed", "ready"),
	})
	if len(got) != 2 || !got[fid(1)] || !got[fid(2)] {
		t.Errorf("Retries = %v, want 00001 and 00002", got)
	}
}

func TestPlanJobGradeMergeReap(t *testing.T) {
	grading := func(t *testing.T) *job.Job {
		return ft(t, 1, ticket.Grading, `worker: "w1"`,
			ftk(t, 1, 1, ticket.Done), ftk(t, 1, 2, ticket.Done), ftk(t, 1, 3, ticket.Done))
	}
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  []string
	}{
		{
			name: "a submitted feature with no graders yet: grade it",
			state: func(t *testing.T) State {
				return alive(fstate(3, grading(t)), "w1")
			},
			want: []string{"grade 00001"},
		},
		{
			name: "every ticket's grader working or blocked: nothing to do",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("g1", 1, 1, "working"),
					jobGrader("g2", 1, 2, "blocked"), jobGrader("g3", 1, 3, "working"))
				s.Graded = map[ticket.ID]bool{fid(1): true} // no verify gate this round
				return s
			},
		},
		{
			name: "graders working or graded this round: nothing to do",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("g2", 1, 2, "working"))
				s.Graded = map[ticket.ID]bool{fid(1): true, {Job: 1, Number: 1}: true, {Job: 1, Number: 3}: true}
				return s
			},
		},
		{
			name: "the verify gate running before a resubmission's regrades: nothing to do",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("gate", 1, 0, "working"))
				// 01 and 03 keep their verdicts, with no grader; 02 waits for the gate.
				s.Graded = map[ticket.ID]bool{{Job: 1, Number: 1}: true, {Job: 1, Number: 3}: true}
				s.GraderStarted = map[ticket.ID]bool{fid(1): true}
				return s
			},
		},
		{
			name: "the verify gate finished: collect it",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("gate", 1, 0, "exited"))
				s.Graded = map[ticket.ID]bool{{Job: 1, Number: 1}: true, {Job: 1, Number: 3}: true}
				s.GraderStarted = map[ticket.ID]bool{fid(1): true}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "kept tickets are neither regraded nor waited on: the one regrade idle, collect it",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("g2", 1, 2, "idle"))
				s.Graded = map[ticket.ID]bool{fid(1): true, {Job: 1, Number: 1}: true, {Job: 1, Number: 3}: true}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "one grader idle, the others working: collect its verdict",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("g1", 1, 1, "idle"),
					jobGrader("g2", 1, 2, "working"), jobGrader("g3", 1, 3, "working"))
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a ticket with no grader and none graded (restart mid-start): start the missing one",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Terminals = append(s.Terminals, jobGrader("g1", 1, 1, "working"), jobGrader("g2", 1, 2, "working"))
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "every ticket graded (an earlier step stopped short of acting): grade it",
			state: func(t *testing.T) State {
				s := alive(fstate(3, grading(t)), "w1")
				s.Graded = map[ticket.ID]bool{fid(1): true, {Job: 1, Number: 1}: true, {Job: 1, Number: 2}: true, {Job: 1, Number: 3}: true}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a feature's graders are not a done ticket's leftovers, nor a dead worker's replacement",
			state: func(t *testing.T) State {
				s := fstate(3, grading(t))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true), jobGrader("g1", 1, 1, "exited"),
					jobGrader("g2", 1, 2, "working"), jobGrader("g3", 1, 3, "working")}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a feature in merging is watched",
			state: func(t *testing.T) State {
				return alive(fstate(3, ft(t, 1, ticket.Merging, `worker: "w1"`, ftk(t, 1, 1, ticket.Done))), "w1")
			},
			want: []string{"watch-merge 00001"},
		},
		{
			name: "a done feature with its worker or worktree left is reaped; a clean one is not",
			state: func(t *testing.T) State {
				s := fstate(3,
					ft(t, 1, ticket.Done, `worker: "w1"`, ftk(t, 1, 1, ticket.Done)),
					ft(t, 2, ticket.Done, `worktree: "/repo-wt/00002"`, ftk(t, 2, 1, ticket.Done)),
					ft(t, 3, ticket.Done, "", ftk(t, 3, 1, ticket.Done)),
				)
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, false)}
				s.Worktrees = []string{"/repo-wt/00002"}
				return s
			},
			want: []string{"reap 00001", "reap 00002"},
		},
		{
			name: "a superseded job with its worktree left is reaped; a failed one waits for a person",
			state: func(t *testing.T) State {
				s := fstate(3,
					ft(t, 1, ticket.Superseded, "superseded_by: [\"00003\"]\nworktree: \"/repo-wt/00001\"", ftk(t, 1, 1, ticket.Ready)),
					ft(t, 2, ticket.Failed, `worktree: "/repo-wt/00002"`, ftk(t, 2, 1, ticket.Ready)),
					ft(t, 3, ticket.Draft, "", ftk(t, 3, 1, ticket.Draft)),
				)
				s.Worktrees = []string{"/repo-wt/00001", "/repo-wt/00002"}
				return s
			},
			want: []string{"reap 00001"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.state(t)
			s.Config.WorktreeRoot = "/repo-wt"
			s.Grading, s.Merging = true, true
			if got := render(Plan(s)); !slices.Equal(got, append([]string{}, tt.want...)) {
				t.Errorf("actions = %q, want %q", got, tt.want)
			}
		})
	}
}

// While paused, Decide starts no agent: dispatch, redispatch and a grading step that would start a
// grader wait as paused. Everything that keeps running work moving goes on.
func TestDecidePaused(t *testing.T) {
	s := fstate(5,
		ft(t, 1, ticket.Ready, ""),
		ft(t, 2, ticket.InProgress, `worker: "w2"`),
		ft(t, 3, ticket.Done, ""),
		ft(t, 4, ticket.Merging, ""),
		ft(t, 5, ticket.Grading, "", ftk(t, 5, 1, ticket.Done)),
		ft(t, 6, ticket.Grading, "", ftk(t, 6, 1, ticket.Done)),
		ft(t, 7, ticket.Ready, ""),
	)
	s.Paused, s.Grading, s.Merging = true, true, true
	s.Config.WorktreeRoot, s.Worktrees = "/repo-wt", []string{"/repo-wt/00003"}
	s.Terminals = []hc.Terminal{jobWorker("w2", 2, false), jobGrader("g6", 6, 1, "idle"), jobWorker("w7", 7, false)}
	s.GraderStarted = map[ticket.ID]bool{{Job: 6, Number: 1}: true}
	s.Graded = map[ticket.ID]bool{fid(6): true} // no verify gate this round

	d := Decide(s)
	if got, want := render(d.Actions), []string{"reap 00003", "watch-merge 00004", "grade 00006", "reap 00007"}; !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	var paused []string
	for _, w := range d.Waiting {
		if w.Kind == WaitPaused {
			paused = append(paused, w.String())
		}
	}
	want := []string{
		"00005 paused: grade would start a grader",
		"00002 paused: redispatch would start a worker",
		"00001 paused: dispatch would start a worker",
	}
	if !slices.Equal(paused, want) {
		t.Errorf("paused waits = %q, want %q", paused, want)
	}

	// Unpaused, the same state starts them.
	s.Paused = false
	if got := render(Plan(s)); !slices.Contains(got, "dispatch 00001") || !slices.Contains(got, "redispatch 00002") || !slices.Contains(got, "grade 00005") {
		t.Errorf("unpaused actions = %q", got)
	}
}

// A chore is graded by verify alone, with no agent, so pause doesn't hold its grading step back;
// a bug's whole-unit grader agent still waits.
func TestDecidePausedVerifyGrade(t *testing.T) {
	s := fstate(5,
		ft(t, 1, ticket.Grading, "kind: chore", ftk(t, 1, 1, ticket.Done)),
		ft(t, 2, ticket.Grading, "kind: chore"),
		ft(t, 3, ticket.Grading, "kind: bug"),
	)
	s.Paused, s.Grading, s.Merging = true, true, true
	s.Config.WorktreeRoot = "/repo-wt"
	d := Decide(s)
	if got, want := render(d.Actions), []string{"grade 00001", "grade 00002"}; !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	if len(d.Waiting) != 1 || d.Waiting[0].String() != "00003 paused: grade would start a grader" {
		t.Errorf("waiting = %q", d.Waiting)
	}
}

// TestDecideWaitKinds checks that every hold says what kind it is and, for an overlap, every active
// job it overlaps and the globs that matched.
func TestDecideWaitKinds(t *testing.T) {
	ready := func(t *testing.T, serial int, touches string) *job.Job {
		return ft(t, serial, ticket.Ready, "", ftk(t, serial, 1, ticket.Ready, "touches: ["+touches+"]"))
	}
	busy := func(t *testing.T, serial int, touches string) *job.Job {
		return ft(t, serial, ticket.InProgress, fmt.Sprintf(`worker: "w%d"`, serial),
			ftk(t, serial, 1, ticket.Ready, "touches: ["+touches+"]"))
	}
	until := now.Add(time.Minute)
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  Wait
	}{
		{
			name: "overlap names every active feature and the matching globs",
			state: func(t *testing.T) State {
				return alive(fstate(5,
					busy(t, 1, `"internal/tui/**"`),
					busy(t, 2, `"docs/**"`),
					busy(t, 3, `"internal/reconcile/plan.go"`),
					ready(t, 4, `"internal/reconcile/**", "cmd/**", "internal/tui/view.go"`),
				), "w1", "w2", "w3")
			},
			want: Wait{ID: fid(4), Kind: WaitOverlap, On: []ticket.ID{fid(1), fid(3)},
				Paths: []string{"internal/reconcile/**", "internal/tui/view.go"}, Reason: "touches overlap 00001, 00003"},
		},
		{
			name: "a ticketless chore overlaps through its spec touches",
			state: func(t *testing.T) State {
				return alive(fstate(5,
					busy(t, 1, `"internal/tui/**"`),
					ft(t, 2, ticket.Ready, "kind: chore\ntouches: [\"internal/tui/view.go\"]"),
				), "w1")
			},
			want: Wait{ID: fid(2), Kind: WaitOverlap, On: []ticket.ID{fid(1)},
				Paths: []string{"internal/tui/view.go"}, Reason: "touches overlap 00001"},
		},
		{
			name: "an overlap's paths name no shared_touches entry",
			state: func(t *testing.T) State {
				s := alive(fstate(5,
					busy(t, 1, `"internal/tui/**", "repoconfig.go"`),
					ready(t, 2, `"repoconfig.go", "internal/tui/view.go", "docs/x.md"`),
				), "w1")
				s.Config.SharedTouches = []string{"repoconfig.go"}
				return s
			},
			want: Wait{ID: fid(2), Kind: WaitOverlap, On: []ticket.ID{fid(1)},
				Paths: []string{"internal/tui/view.go"}, Reason: "touches overlap 00001"},
		},
		{
			name: "max_workers",
			state: func(t *testing.T) State {
				return alive(fstate(1, busy(t, 1, `"a"`), ready(t, 2, `"b"`)), "w1")
			},
			want: Wait{ID: fid(2), Kind: WaitMaxWorkers, Reason: "max_workers (1) reached"},
		},
		{
			name: "leftover",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, `"a"`))
				s.Terminals = []hc.Terminal{jobWorker("w1", 1, true)}
				return s
			},
			want: Wait{ID: fid(1), Kind: WaitLeftover, Reason: "old worker w1 live: reap it, or fail and retry to resume",
				Left: []string{"terminal w1"}, Unsafe: []string{"terminal w1 is live"}},
		},
		{
			name: "backoff",
			state: func(t *testing.T) State {
				s := fstate(3, ready(t, 1, `"a"`))
				s.Backoff = map[ticket.ID]time.Time{fid(1): until}
				return s
			},
			want: Wait{ID: fid(1), Kind: WaitBackoff, Until: until, Reason: "dispatch failed; retrying at 15:05:05"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Decide(tt.state(t))
			if len(d.Waiting) != 1 {
				t.Fatalf("waiting = %+v, want one", d.Waiting)
			}
			got := d.Waiting[0]
			if got.ID != tt.want.ID || got.Kind != tt.want.Kind || !slices.Equal(got.On, tt.want.On) ||
				!slices.Equal(got.Paths, tt.want.Paths) || !got.Until.Equal(tt.want.Until) || got.Reason != tt.want.Reason ||
				!slices.Equal(got.Left, tt.want.Left) || !slices.Equal(got.Unsafe, tt.want.Unsafe) {
				t.Errorf("wait = %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestDecideDiffHolds(t *testing.T) {
	active := func(t *testing.T, status ticket.Status) *job.Job {
		return ft(t, 1, status, `worker: "w1"`, ftk(t, 1, 1, ticket.Done, `touches: ["internal/actions/**", "internal/worker/**", "shared.go"]`))
	}
	ready := func(t *testing.T, touches string) *job.Job {
		return ft(t, 2, ticket.Ready, "", ftk(t, 2, 1, ticket.Ready, "touches: ["+touches+"]"))
	}
	diffed := func(files ...string) GitFacts { return GitFacts{Changed: files, Head: "abc", Diffed: true} }
	type diffCase struct {
		name    string
		status  ticket.Status
		on      bool // diff_holds
		git     GitFacts
		touches string
		// wantPaths, when set, are the Wait's paths; else the job dispatches with reason.
		wantPaths []string
		reason    string
	}
	tests := []diffCase{
		{name: "off: a merging job holds by declared touches", status: ticket.Merging, git: diffed("internal/actions/a.go"),
			touches: `"internal/worker/w.go"`, wantPaths: []string{"internal/worker/w.go"}},
		{name: "on: a diff that misses the touches releases", status: ticket.Merging, on: true, git: diffed("internal/actions/a.go"),
			touches: `"internal/worker/w.go"`, reason: "released past 00001: its diff misses our touches"},
		{name: "on: an empty diff releases", status: ticket.Merging, on: true, git: diffed(),
			touches: `"internal/worker/**"`, reason: "released past 00001: its diff misses our touches"},
		{name: "on: a diff that reaches the touches holds", status: ticket.Merging, on: true,
			git: diffed("internal/actions/a.go", "internal/worker/w.go"), touches: `"docs/**", "internal/worker/*.go", "internal/actions/b.go"`,
			wantPaths: []string{"internal/worker/*.go"}},
		{name: "on: a deleted file holds", status: ticket.Merging, on: true, git: diffed("internal/worker/gone.go"),
			touches: `"internal/worker/gone.go"`, wantPaths: []string{"internal/worker/gone.go"}},
		{name: "on: a diff git couldn't give holds by declared touches", status: ticket.Merging, on: true,
			git: GitFacts{Err: "boom"}, touches: `"internal/worker/w.go"`, wantPaths: []string{"internal/worker/w.go"}},
		{name: "on: a changed shared path holds nothing", status: ticket.Merging, on: true, git: diffed("shared.go"),
			touches: `"shared.go", "internal/worker/w.go"`, reason: "released past 00001: its diff misses our touches"},
		{name: "on: no declared overlap is no release", status: ticket.Merging, on: true, git: diffed("internal/actions/a.go"),
			touches: `"docs/**"`},
	}
	for _, st := range []ticket.Status{ticket.InProgress, ticket.Grading, ticket.Review} {
		tests = append(tests, diffCase{name: "on: a job in " + string(st) + " holds by declared touches", status: st, on: true, git: diffed("internal/actions/a.go"),
			touches: `"internal/worker/w.go"`, wantPaths: []string{"internal/worker/w.go"}})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := alive(fstate(5, active(t, tt.status), ready(t, tt.touches)), "w1")
			s.Config.DiffHolds = tt.on
			s.Config.SharedTouches = []string{"shared.go"}
			s.Git = map[ticket.ID]GitFacts{fid(1): tt.git}
			d := Decide(s)
			var dispatched *Action
			for i, a := range d.Actions {
				if a.ID == fid(2) && a.Kind == Dispatch {
					dispatched = &d.Actions[i]
				}
			}
			if tt.wantPaths != nil {
				if dispatched != nil || len(d.Waiting) != 1 || d.Waiting[0].Kind != WaitOverlap ||
					!slices.Equal(d.Waiting[0].On, []ticket.ID{fid(1)}) || !slices.Equal(d.Waiting[0].Paths, tt.wantPaths) {
					t.Fatalf("actions %v, waiting %+v; want 00002 held on 00001 by %q", d.Actions, d.Waiting, tt.wantPaths)
				}
				return
			}
			if dispatched == nil || dispatched.Reason != tt.reason {
				t.Fatalf("actions %v, waiting %+v; want dispatch 00002 (%s)", d.Actions, d.Waiting, tt.reason)
			}
		})
	}
}

func TestDecideCollisions(t *testing.T) {
	merging := ft(t, 1, ticket.Merging, "", ftk(t, 1, 1, ticket.Done, `touches: ["internal/actions/**", "shared.go"]`))
	released := ft(t, 2, ticket.InProgress, `worker: "w2"`, ftk(t, 2, 1, ticket.Ready, `touches: ["internal/actions/x/**", "shared.go"]`))
	apart := ft(t, 3, ticket.Grading, "", ftk(t, 3, 1, ticket.Done, `touches: ["docs/**"]`))
	head := "0123456789abcdef0123"
	state := func(on bool, files ...string) State {
		s := alive(fstate(5, merging, released, apart), "w2")
		s.Config.DiffHolds = on
		s.Config.SharedTouches = []string{"shared.go"}
		s.Git = map[ticket.ID]GitFacts{fid(1): {Changed: files, Head: head, Diffed: true}}
		return s
	}
	collisions := func(s State) []Action {
		var out []Action
		for _, a := range Decide(s).Actions {
			if a.Kind == Collision {
				out = append(out, a)
			}
		}
		return out
	}
	want := "00001's diff now reaches 00002's touches: internal/actions/x/a.go (head 0123456789ab)"
	s := state(true, "internal/actions/b.go", "internal/actions/x/a.go", "shared.go", "docs/y.md")
	got := collisions(s)
	if len(got) != 1 || got[0].ID != fid(1) || got[0].Reason != want {
		t.Fatalf("collisions %v, want one: %s", got, want)
	}
	if c := collisions(state(false, "internal/actions/x/a.go")); len(c) != 0 {
		t.Fatalf("diff_holds off: collisions %v", c)
	}
	if c := collisions(state(true, "internal/actions/b.go", "shared.go")); len(c) != 0 {
		t.Fatalf("diff missing the released job's touches: collisions %v", c)
	}
	// Once logged at this head, never again; a new head logs it again.
	s.Collided = Collided([]events.Event{{Ticket: "00001", Actor: string(ticket.Rotor), Detail: want}})
	if c := collisions(s); len(c) != 0 {
		t.Fatalf("logged collision planned again: %v", c)
	}
	s.Git[fid(1)] = GitFacts{Changed: []string{"internal/actions/x/a.go"}, Head: "fedcba9876543210", Diffed: true}
	if c := collisions(s); len(c) != 1 {
		t.Fatalf("new head: collisions %v, want one", c)
	}
}

// The pass's own record doesn't trigger another pass.
func TestRelevant(t *testing.T) {
	for p, want := range map[string]bool{
		"/r/jobs/f-00001/spec.md":       true,
		"/r/state/events.jsonl":         true,
		"/r/state/lock":                 false,
		"/r/state/reconcile":            false,
		"/r/state/reconcile/last.json":  false,
		"/r/state/reconcile/.last-1.js": false,
		"/r/README.md":                  false,
	} {
		if got := relevant("/r", p); got != want {
			t.Errorf("relevant(%s) = %v, want %v", p, got, want)
		}
	}
}

// A bug is graded as a whole: one grader labelled with the job's serial, whatever its tickets.
func TestPlanWholeUnitGrade(t *testing.T) {
	unitGrader := func(phase string) hc.Terminal {
		term := jobGrader("g1", 1, 0, phase)
		if term.Label(hc.LabelGrades) != "00001" {
			t.Fatalf("whole-unit grader label = %q", term.Label(hc.LabelGrades))
		}
		return term
	}
	for _, tt := range []struct {
		name    string
		tickets bool
		state   func(s State) State
		want    []string
	}{
		{"no grader yet: grade it", false, func(s State) State { return s }, []string{"grade 00001"}},
		{"its grader running: nothing to do", false, func(s State) State {
			s.Terminals = append(s.Terminals, unitGrader("working"))
			return s
		}, nil},
		{"its grader running, with done tickets: nothing to do", true, func(s State) State {
			s.Terminals = append(s.Terminals, unitGrader("working"))
			return s
		}, nil},
		{"its grader idle: collect the verdict", true, func(s State) State {
			s.Terminals = append(s.Terminals, unitGrader("idle"))
			return s
		}, []string{"grade 00001"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var tickets []*ticket.Ticket
			if tt.tickets {
				tickets = []*ticket.Ticket{ftk(t, 1, 1, ticket.Done), ftk(t, 1, 2, ticket.Done)}
			}
			s := tt.state(alive(fstate(3, ft(t, 1, ticket.Grading, "worker: \"w1\"\nkind: bug", tickets...)), "w1"))
			s.Config.WorktreeRoot = "/repo-wt"
			s.Grading = true
			if got := render(Plan(s)); !slices.Equal(got, tt.want) {
				t.Errorf("actions = %q, want %q", got, tt.want)
			}
		})
	}
	// Paused: a bug whose grader started this round is only collected, not waited on.
	s := alive(fstate(3, ft(t, 1, ticket.Grading, "worker: \"w1\"\nkind: bug")), "w1")
	s.Paused, s.Grading = true, true
	s.Terminals = append(s.Terminals, unitGrader("idle"))
	s.GraderStarted = map[ticket.ID]bool{fid(1): true}
	if got := render(Decide(s).Actions); !slices.Equal(got, []string{"grade 00001"}) {
		t.Errorf("paused actions = %q", got)
	}
}

// A job's review worktrees are leftovers: a done job's are reaped, and a ready job's are safe to
// reap before it is dispatched again.
func TestPlanReviewWorktreeLeftovers(t *testing.T) {
	wt := "/repo-wt/proj-00001-review-security"
	s := fstate(3, touching(t, 1, ticket.Done, "", "a"), touching(t, 2, ticket.Ready, "", "b"))
	s.Reviews = map[ticket.ID][]string{fid(1): {wt}, fid(2): {"/repo-wt/proj-00002-review"}}
	var got []string
	for _, a := range Plan(s) {
		got = append(got, a.String())
	}
	want := []string{"reap 00001 (review worktree " + wt + ")", "reap 00002 (safe leftover: review worktree /repo-wt/proj-00002-review)"}
	if !slices.Equal(got, want) {
		t.Errorf("plan = %q, want %q", got, want)
	}
	left := s.leftovers(jobUnit(s.Config, s.Jobs[0]))
	if !left.Blocks() || len(left.Unsafe()) != 0 {
		t.Errorf("leftovers = %+v: want blocking and safe", left)
	}
}

// A draft's shaping session, labelled with its job, is no leftover: readying the job dispatches it.
func TestPlanShaperIsNoLeftover(t *testing.T) {
	s := fstate(3, touching(t, 1, ticket.Ready, "", "a"))
	shaper := jobGrader("t9", 1, 1, "idle")
	delete(shaper.Labels, hc.LabelGrades)
	shaper.Labels[hc.LabelRole] = hc.RoleShaper
	s.Terminals = append(s.Terminals, shaper)
	if left := s.leftovers(jobUnit(s.Config, s.Jobs[0])); len(left.Terminals) != 0 {
		t.Errorf("leftovers = %+v, want no terminals", left)
	}
	if got := render(Plan(s)); !slices.Equal(got, []string{"dispatch 00001"}) {
		t.Errorf("plan = %q, want the job dispatched", got)
	}
}

// jobReviewer is a terminal labelled as reviewer name (hc.RoleJudge for review.Judge) of job
// serial.
func jobReviewer(addr string, serial int, name, phase string) hc.Terminal {
	role := hc.RoleReviewer
	if name == "judge" {
		role = hc.RoleJudge
	}
	term := jobGrader(addr, serial, 1, phase)
	delete(term.Labels, hc.LabelGrades)
	term.Labels[hc.LabelRole], term.Labels[hc.LabelReviewer] = role, name
	return term
}

// A job in review gets a review step unless every review terminal it has is busy; paused, it
// waits until the round's agents have started. Reviewers and judges are never taken for workers.
func TestPlanReview(t *testing.T) {
	s := fstate(5,
		ft(t, 1, ticket.Review, ""),
		ft(t, 2, ticket.Review, ""),
		ft(t, 3, ticket.Review, ""),
		ft(t, 4, ticket.Review, ""),
		ft(t, 5, ticket.InProgress, `worker: "w5"`),
	)
	s.Reviewing = true
	s.Config.WorktreeRoot = "/repo-wt"
	s.Terminals = []hc.Terminal{
		jobReviewer("r2a", 2, "security", "working"), jobReviewer("r2b", 2, "tests", "working"),
		jobReviewer("r3a", 3, "security", "working"), jobReviewer("r3b", 3, "tests", "idle"),
		jobReviewer("j4", 4, "judge", "exited"),
		jobWorker("w5", 5, true), jobReviewer("r5", 5, "security", "working"),
	}
	if got, want := render(Plan(s)), []string{"review 00001", "review 00003", "review 00004"}; !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	s.Terminals[5] = jobWorker("w5", 5, false)
	if got := render(Plan(s)); !slices.Contains(got, "redispatch 00005") {
		t.Errorf("a live reviewer kept a dead worker alive: %q", got)
	}

	s.Reviewing = false
	if got := render(Plan(s)); slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "review") }) {
		t.Errorf("no review hook, actions = %q", got)
	}

	s.Reviewing, s.Paused = true, true
	s.ReviewStarted = map[ticket.ID]bool{fid(3): true}
	d := Decide(s)
	if got, want := render(d.Actions), []string{"review 00003"}; !slices.Equal(got, want) {
		t.Errorf("paused actions = %q, want %q", got, want)
	}
	var paused []string
	for _, w := range d.Waiting {
		if w.Kind == WaitPaused && w.ID.Job != 5 {
			paused = append(paused, w.String())
		}
	}
	if want := []string{"00001 paused: review would start a reviewer or the judge", "00004 paused: review would start a reviewer or the judge"}; !slices.Equal(paused, want) {
		t.Errorf("paused waits = %q, want %q", paused, want)
	}
}
