package review_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestMergeLocalFastForward(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	ctx := t.Context()
	g := gitx.Git{}
	tip := testutil.Git(t, cfg.Root, "rev-parse", branch)

	m, err := review.PrepareLocal(ctx, g, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !m.FastForward || m.Merged || m.Branch != branch || m.Into != "main" {
		t.Fatalf("PrepareLocal = %+v, want a fast-forward of %s into main", m, branch)
	}
	if !strings.Contains(m.Prompt(), "fast-forward main") {
		t.Fatalf("Prompt = %q", m.Prompt())
	}
	res, err := review.MergeLocal(ctx, g, cfg, id1, false)
	if err != nil {
		t.Fatal(err)
	}
	if head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); head != tip || res.Commit != tip {
		t.Fatalf("main at %s (result %s), want the branch tip %s", head, res.Commit, tip)
	}
	if s := status(t, cfg.Root).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	if ev := lastEvent(t, cfg.Root); ev.Ticket != "00001" || ev.To != string(ticket.Done) || ev.Actor != string(ticket.Rotor) ||
		!strings.Contains(ev.Detail, "fast-forwarded main") || ev != res.Event {
		t.Fatalf("event %+v (result %+v)", ev, res.Event)
	}
	if _, err := review.PrepareLocal(ctx, g, cfg, id1); err == nil || !strings.Contains(err.Error(), "job 00001 is done, not merging") {
		t.Errorf("PrepareLocal on a done feature: %v", err)
	}
}

func TestMergeLocalRefusesDirtyCheckout(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.WriteFile(t, cfg.Root, ".gitignore", ".scratch/\n.rotor/\nmore\n")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	_, err := review.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true)
	if _, ok := errors.AsType[*review.DirtyError](err); !ok {
		t.Fatalf("MergeLocal = %v, want a DirtyError", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "uncommitted changes") || !strings.Contains(msg, ".gitignore") || !strings.Contains(msg, "commit or stash") {
		t.Fatalf("message %q", msg)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved")
	}
	if s := status(t, cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}
}

func TestMergeLocalIgnoresUntrackedFiles(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.WriteFile(t, cfg.Root, "scratch.txt", "x\n")
	if _, err := review.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err != nil {
		t.Fatal(err)
	}
}

func TestMergeLocalDiverged(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	ctx := t.Context()
	g := gitx.Git{}
	commitOn(t, cfg.Root, "main", "other.txt")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	m, err := review.PrepareLocal(ctx, g, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if m.FastForward || m.Merged || !strings.Contains(m.Prompt(), "create a merge commit") {
		t.Fatalf("PrepareLocal = %+v, prompt %q", m, m.Prompt())
	}

	// Unconfirmed: refused, nothing changes.
	_, err = review.MergeLocal(ctx, g, cfg, id1, false)
	if _, ok := errors.AsType[*review.DivergedError](err); !ok || !strings.Contains(err.Error(), "diverged from main") {
		t.Fatalf("MergeLocal = %v, want a DivergedError", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved without confirmation")
	}
	if s := status(t, cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}

	// Confirmed: a merge commit with both parents.
	res, err := review.MergeLocal(ctx, g, cfg, id1, true)
	if err != nil {
		t.Fatal(err)
	}
	parents := strings.Fields(testutil.Git(t, cfg.Root, "rev-list", "--parents", "-n1", "HEAD"))
	if len(parents) != 3 || parents[1] != head || parents[2] != testutil.Git(t, cfg.Root, "rev-parse", branch) {
		t.Fatalf("HEAD parents %v, want main %s and the branch", parents, head)
	}
	if msg := testutil.Git(t, cfg.Root, "log", "-1", "--format=%B"); !strings.HasPrefix(msg, "feat(feat): Do the thing\n\n") ||
		!strings.Contains(msg, "rotor job 00001") {
		t.Fatalf("merge message %q", msg)
	}
	if !strings.Contains(res.String(), "merge commit") || status(t, cfg.Root).Status != ticket.Done {
		t.Fatalf("result %q, status %s", res, status(t, cfg.Root).Status)
	}
}

func TestMergeLocalConflictAborts(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.Git(t, cfg.Root, "checkout", "-q", "main")
	testutil.WriteFile(t, cfg.Root, "work.txt", "conflicting\n")
	testutil.Git(t, cfg.Root, "add", "work.txt")
	testutil.Git(t, cfg.Root, "commit", "-q", "-m", "conflict")
	head := testutil.Git(t, cfg.Root, "rev-parse", "HEAD")

	_, err := review.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, true)
	if err == nil || !strings.Contains(err.Error(), "merge aborted") {
		t.Fatalf("MergeLocal = %v, want an aborted merge", err)
	}
	if got := testutil.Git(t, cfg.Root, "rev-parse", "HEAD"); got != head {
		t.Fatal("main moved")
	}
	if st := testutil.Git(t, cfg.Root, "status", "--porcelain", "--untracked-files=no"); st != "" {
		t.Fatalf("main checkout left dirty: %q", st)
	}
	if s := status(t, cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s, want review", s)
	}
}

func TestMergeLocalAlreadyMerged(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Merging)
	testutil.Git(t, cfg.Root, "merge", "-q", "--ff-only", branch)
	m, err := review.PrepareLocal(t.Context(), gitx.Git{}, cfg, id1)
	if err != nil || !m.Merged {
		t.Fatalf("PrepareLocal = %+v, %v; want merged", m, err)
	}
	if _, err := review.MergeLocal(t.Context(), gitx.Git{}, cfg, id1, false); err != nil {
		t.Fatal(err)
	}
	if s := status(t, cfg.Root).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
}

func TestPrepareLocalRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) config.Config
		want  string
	}{
		{"not in merging", func(t *testing.T) config.Config {
			return project(t, config.MergeLocal, ticket.Grading)
		}, "is grading, not merging"},
		{"merge policy pr with a remote", func(t *testing.T) config.Config {
			cfg := project(t, config.MergePR, ticket.Merging, `pr: "https://example.invalid/pr/7"`)
			withRemote(t, cfg.Root)
			return cfg
		}, "merges through https://example.invalid/pr/7, not locally"},
		{"another branch checked out", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			withRemote(t, cfg.Root)
			testutil.Git(t, cfg.Root, "checkout", "-q", "-b", "side")
			return cfg
		}, "has side checked out, not the default branch main"},
		{"detached HEAD", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			withRemote(t, cfg.Root)
			testutil.Git(t, cfg.Root, "checkout", "-q", "--detach")
			return cfg
		}, "detached HEAD"},
		{"a ticket", func(t *testing.T) config.Config {
			return project(t, config.MergeLocal, ticket.Merging)
		}, "is a ticket"},
		{"no branch", func(t *testing.T) config.Config {
			cfg := project(t, config.MergeLocal, ticket.Merging)
			testutil.Git(t, cfg.Root, "branch", "-q", "-D", branch)
			return cfg
		}, "branch " + branch + " doesn't exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.setup(t)
			id := id1
			if tc.name == "a ticket" {
				id = ticket.ID{Job: 1, Number: 1}
			}
			_, err := review.PrepareLocal(t.Context(), gitx.Git{}, cfg, id)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PrepareLocal = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMergeLocalFallbackWithoutRemote(t *testing.T) {
	cfg := project(t, config.MergePR, ticket.Merging)
	m, err := review.PrepareLocal(t.Context(), gitx.Git{}, cfg, id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Warning, "falling back to local") {
		t.Fatalf("Warning = %q", m.Warning)
	}
}
