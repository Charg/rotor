package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const reviewBranch = "rotor/00001-06-in-review"

// mergeBoard is an action board whose root is a git repository with merge_policy local and the
// review ticket's (06) branch one commit ahead of main; diverged adds a commit to main too.
func mergeBoard(t *testing.T, diverged bool) *actionBoard {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "rotor-test", "GIT_AUTHOR_EMAIL": "rotor@example.invalid",
		"GIT_COMMITTER_NAME": "rotor-test", "GIT_COMMITTER_EMAIL": "rotor@example.invalid",
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_SYSTEM": "/dev/null",
	} {
		t.Setenv(k, v)
	}
	b := newActionBoard(t, Options{})
	testutil.Git(t, b.root, "init", "-q", "-b", "main")
	testutil.WriteFile(t, b.root, "README", "hi\n")
	testutil.Git(t, b.root, "add", "README")
	testutil.Git(t, b.root, "commit", "-q", "-m", "init")
	testutil.Git(t, b.root, "branch", reviewBranch)
	testutil.Git(t, b.root, "checkout", "-q", reviewBranch)
	testutil.Git(t, b.root, "commit", "-q", "--allow-empty", "-m", "work")
	testutil.Git(t, b.root, "checkout", "-q", "main")
	if diverged {
		testutil.Git(t, b.root, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	}
	cfg := config.Default(b.root)
	cfg.MergePolicy = config.MergeLocal
	b.opts.Config = cfg
	b.pick(t, 6)
	return b
}

func TestActionMergeFastForward(t *testing.T) {
	b := mergeBoard(t, false)
	b.press(t, "m")
	if b.mode != modeConfirm || !strings.Contains(b.confirm.prompt, "fast-forward main to "+reviewBranch) {
		t.Fatalf("mode %v, prompt %q", b.mode, b.confirm.prompt)
	}
	if !strings.Contains(b.screen(), "fast-forward main") {
		t.Error("prompt not on screen")
	}
	b.press(t, "y")
	b.wantNotice(t, "00001/06 → done: fast-forwarded main "+reviewBranch, false)
	if s := b.status(t, 6); s != ticket.Done {
		t.Errorf("status %s", s)
	}
	if head, tip := testutil.Git(t, b.root, "rev-parse", "main"), testutil.Git(t, b.root, "rev-parse", reviewBranch); head != tip {
		t.Errorf("main %s, branch %s", head, tip)
	}
}

func TestActionMergeDivergedNeedsConfirmation(t *testing.T) {
	b := mergeBoard(t, true)
	head := testutil.Git(t, b.root, "rev-parse", "main")
	b.press(t, "m")
	if b.mode != modeConfirm || !strings.Contains(b.confirm.prompt, "diverged from main: create a merge commit") {
		t.Fatalf("mode %v, prompt %q", b.mode, b.confirm.prompt)
	}
	b.press(t, "n")
	b.wantNotice(t, "cancelled", false)
	if s := b.status(t, 6); s != ticket.Review || testutil.Git(t, b.root, "rev-parse", "main") != head {
		t.Fatalf("cancelled merge changed something: status %s", s)
	}

	b.press(t, "m", "y")
	b.wantNotice(t, "merge commit", false)
	if s := b.status(t, 6); s != ticket.Done {
		t.Errorf("status %s", s)
	}
	if n := testutil.Git(t, b.root, "rev-list", "--count", "--merges", "main"); n != "1" {
		t.Errorf("merge commits %s", n)
	}
}

func TestActionMergeRefusesDirtyCheckout(t *testing.T) {
	b := mergeBoard(t, false)
	testutil.WriteFile(t, b.root, "README", "changed\n")
	b.press(t, "m")
	if b.mode != modeBoard {
		t.Fatalf("asked to confirm a merge into a dirty checkout: %q", b.confirm.prompt)
	}
	b.wantNotice(t, "merge: the main checkout has uncommitted changes (1 file: M README): commit or stash them", true)
	if s := b.status(t, 6); s != ticket.Review {
		t.Errorf("status %s", s)
	}
}

func TestActionMergeRefusesPRPolicy(t *testing.T) {
	b := mergeBoard(t, false)
	testutil.Git(t, b.root, "remote", "add", "origin", "https://example.invalid/o/r.git")
	b.opts.Config.MergePolicy = config.MergePR
	b.press(t, "m")
	b.wantNotice(t, "merge_policy is pr: 00001/06 merges through its PR, not locally", true)
}

// press presses keys, running the git work they start to completion and feeding back the merge
// plans and notices it produces (settle feeds back only screen reads, notices and attaches).
func (b *actionBoard) press(t *testing.T, keys ...string) {
	t.Helper()
	for _, k := range keys {
		_, cmd := b.Update(key(k))
		for cmd != nil {
			msg := cmd()
			switch msg.(type) {
			case mergeMsg, NoticeMsg:
				_, cmd = b.Update(msg)
			default:
				cmd = nil
			}
		}
	}
}

// m on a review feature is action.Merge for the feature: its branch merged locally, the feature
// done.
func TestActionMergeFeature(t *testing.T) {
	b := mergeBoard(t, false)
	const featureBranch = "rotor/00001-rotor"
	testutil.Git(t, b.root, "branch", featureBranch)
	testutil.Git(t, b.root, "checkout", "-q", featureBranch)
	testutil.Git(t, b.root, "commit", "-q", "--allow-empty", "-m", "feature work")
	testutil.Git(t, b.root, "checkout", "-q", "main")
	testutil.WriteFile(t, b.root, ".scratch/rotor-00001/spec.md", "---\nstatus: review\n---\n# The feature\n")
	b.reload(t)
	b.pickFeature(t, 1)
	if !slices.Contains(b.actionHints(), "m merge") {
		t.Errorf("hints %v", b.actionHints())
	}
	b.press(t, "m")
	if b.mode != modeConfirm || !strings.Contains(b.confirm.prompt, "merge 00001: fast-forward main to "+featureBranch) {
		t.Fatalf("mode %v, prompt %q", b.mode, b.confirm.prompt)
	}
	b.press(t, "y")
	b.wantNotice(t, "00001 → done: fast-forwarded main "+featureBranch, false)
	if f := b.feature(t); f.Status != ticket.Done {
		t.Errorf("feature %s", f.Status)
	}
	if head, tip := testutil.Git(t, b.root, "rev-parse", "main"), testutil.Git(t, b.root, "rev-parse", featureBranch); head != tip {
		t.Errorf("main %s, branch %s", head, tip)
	}
}
