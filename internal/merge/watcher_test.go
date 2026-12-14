package merge_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// branch is job 00001's default branch (dispatch.JobPlanFor).
const branch = "rotor/00001-feat"

// id1 is job 00001, the subject of most tests here.
var id1 = ticket.JobID(1)

// gitIdentity lets gitx (which runs the real git) commit in tests.
func gitIdentity(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "rotor-test")
	t.Setenv("GIT_AUTHOR_EMAIL", "rotor@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "rotor-test")
	t.Setenv("GIT_COMMITTER_EMAIL", "rotor@example.invalid")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
}

// project is a repository with job 00001 ("Do the thing", its one ticket done) in status and
// its branch one commit ahead of main. extra lines go in the spec's frontmatter.
func project(t *testing.T, policy string, status ticket.Status, extra ...string) config.Config {
	t.Helper()
	gitIdentity(t)
	repo := testutil.GitRepo(t)
	testutil.WriteFile(t, repo, ".gitignore", "jobs/\n.rotor/\n")
	testutil.Git(t, repo, "add", ".gitignore")
	testutil.Git(t, repo, "commit", "-q", "-m", "ignore")
	commitOn(t, repo, branch, "work.txt")
	cfg := config.Default(repo)
	cfg.Data = t.TempDir() // apart from the repo, so a state path built from Root fails
	writeJob(t, cfg.Data, status, extra...)
	cfg.MergePolicy = policy
	return cfg
}

func writeJob(t *testing.T, root string, status ticket.Status, extra ...string) {
	t.Helper()
	testutil.WriteFile(t, root, "jobs/feat-00001/spec.md",
		fmt.Sprintf("---\nstatus: %s\n%s\n---\n# Do the thing\n", status, strings.Join(extra, "\n")))
	testutil.WriteFile(t, root, "jobs/feat-00001/issues/01-t1.md", "---\ntitle: T1\nstatus: done\n---\n\n# 01\n")
}

// commitOn adds a commit touching file to branch (creating it at HEAD) and returns to main.
func commitOn(t *testing.T, repo, b, file string) {
	t.Helper()
	if !branchExists(t, repo, b) {
		testutil.Git(t, repo, "branch", b)
	}
	testutil.Git(t, repo, "checkout", "-q", b)
	testutil.WriteFile(t, repo, file, file+"\n")
	testutil.Git(t, repo, "add", file)
	testutil.Git(t, repo, "commit", "-q", "-m", "add "+file)
	testutil.Git(t, repo, "checkout", "-q", "main")
}

func branchExists(t *testing.T, repo, b string) bool {
	ok, err := gitx.Git{}.BranchExists(t.Context(), repo, b)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// withRemote gives repo an origin: a bare repository with main pushed and origin/HEAD set.
func withRemote(t *testing.T, repo string) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	testutil.Git(t, repo, "init", "-q", "--bare", bare)
	testutil.Git(t, repo, "remote", "add", "origin", bare)
	testutil.Git(t, repo, "push", "-q", "origin", "main")
	testutil.Git(t, repo, "remote", "set-head", "origin", "main")
	return bare
}

// status returns job 00001 as it is on disk.
func status(t *testing.T, root string) *job.Job {
	t.Helper()
	f, err := job.Find(root, id1.Job)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func lastEvent(t *testing.T, root string) events.Event {
	t.Helper()
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 {
		t.Fatal("no events")
	}
	return evs[len(evs)-1]
}

// fakeGH answers gh from canned output: the reply whose key is the longest prefix of the joined
// args. It records every call.
type fakeGH struct {
	mu      sync.Mutex
	replies map[string]ghReply
	calls   [][]string
}

type ghReply struct {
	out string
	err error
}

func (g *fakeGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, args)
	joined := strings.Join(args, " ")
	best, found := "", false
	for k := range g.replies {
		if strings.HasPrefix(joined, k) && len(k) >= len(best) {
			best, found = k, true
		}
	}
	if !found {
		return nil, errors.New("unexpected gh " + joined)
	}
	r := g.replies[best]
	return []byte(r.out), r.err
}

func (g *fakeGH) called(prefix string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			return c
		}
	}
	return nil
}

func TestResolve(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, policy string
		remote       bool
		want         string
		fallback     bool
	}{
		{"local", config.MergeLocal, false, config.MergeLocal, false},
		{"local with a remote", config.MergeLocal, true, config.MergeLocal, false},
		{"pr", config.MergePR, true, config.MergePR, false},
		{"auto", config.MergeAuto, true, config.MergeAuto, false},
		{"pr without a remote", config.MergePR, false, config.MergeLocal, true},
		{"auto without a remote", config.MergeAuto, false, config.MergeLocal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := project(t, tc.policy, ticket.Merging)
			if tc.remote {
				withRemote(t, cfg.Root)
			}
			got, err := merge.Resolve(ctx, gitx.Git{}, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got.Policy != tc.want || got.Fallback() != tc.fallback || got.Base != "main" {
				t.Fatalf("Resolve = %+v (fallback %v), want policy %s fallback %v base main", got, got.Fallback(), tc.want, tc.fallback)
			}
			if w := got.FallbackWarning(); (w != "") != tc.fallback || (tc.fallback && !strings.Contains(w, "no remote")) {
				t.Fatalf("FallbackWarning = %q", w)
			}
		})
	}
}
