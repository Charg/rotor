package grade_test

import (
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// regradeRepo is a repository whose branch job has ticket 00009/01 (touches a/**, its commit
// adds a/x.go) and 00009/02 (touches b/**, its commit adds b/y.go and, outside its touches,
// extra/z.go), both graded satisfied at the branch's HEAD, which is checked out.
type regradeRepo struct {
	dir     string
	graded  string
	tickets []*ticket.Ticket
}

func rid(n int) ticket.ID { return ticket.ID{Job: 9, Number: n} }

func newRegradeRepo(t *testing.T) *regradeRepo {
	t.Helper()
	dir := testutil.GitRepo(t)
	testutil.Git(t, dir, "checkout", "-q", "-b", "job")
	commit(t, dir, "feat: one\n\nRotor-Ticket: 00009/01", map[string]string{"a/x.go": "x\n"})
	commit(t, dir, "feat: two\n\nRotor-Ticket: 00009/02", map[string]string{"b/y.go": "y\n", "extra/z.go": "z\n"})
	return &regradeRepo{
		dir:    dir,
		graded: testutil.Git(t, dir, "rev-parse", "HEAD"),
		tickets: []*ticket.Ticket{
			{ID: rid(1), Touches: []string{"a/**"}},
			{ID: rid(2), Touches: []string{"b/**"}},
		},
	}
}

// commit writes files in dir and commits them with msg.
func commit(t *testing.T, dir, msg string, files map[string]string) {
	t.Helper()
	for path, content := range files {
		testutil.WriteFile(t, dir, path, content)
		testutil.Git(t, dir, "add", path)
	}
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// regrade runs grade.Regrade with both tickets graded at r.graded, or at heads when given.
func (r *regradeRepo) regrade(t *testing.T, heads map[ticket.ID]string) (regrade, keep []ticket.ID) {
	t.Helper()
	if heads == nil {
		heads = map[ticket.ID]string{rid(1): r.graded, rid(2): r.graded}
	}
	regrade, keep, err := grade.Regrade(t.Context(), gitx.Git{}, r.dir, "job", r.tickets, heads)
	if err != nil {
		t.Fatal(err)
	}
	return regrade, keep
}

func TestRegrade(t *testing.T) {
	one, two, both := []ticket.ID{rid(1)}, []ticket.ID{rid(2)}, []ticket.ID{rid(1), rid(2)}
	for _, tc := range []struct {
		name          string
		change        func(t *testing.T, r *regradeRepo)
		heads         func(r *regradeRepo) map[ticket.ID]string
		regrade, keep []ticket.ID
	}{
		{name: "nothing changed", change: func(*testing.T, *regradeRepo) {}, keep: both},
		{name: "an unrelated file changed", change: func(t *testing.T, r *regradeRepo) {
			commit(t, r.dir, "fix: other", map[string]string{"c/other.go": "c\n"})
		}, keep: both},
		{name: "a file in a ticket's touches changed", change: func(t *testing.T, r *regradeRepo) {
			commit(t, r.dir, "fix: tidy", map[string]string{"a/new.go": "n\n"})
		}, regrade: one, keep: two},
		{name: "a file its own commit changed outside its touches changed again", change: func(t *testing.T, r *regradeRepo) {
			commit(t, r.dir, "fix: tidy", map[string]string{"extra/z.go": "zz\n"})
		}, regrade: two, keep: one},
		{name: "a new commit with its trailer", change: func(t *testing.T, r *regradeRepo) {
			commit(t, r.dir, "fix: one again\n\nRotor-Ticket: 00009/01", nil)
		}, regrade: one, keep: two},
		{name: "a clean merge from main changing its touches", change: func(t *testing.T, r *regradeRepo) {
			testutil.Git(t, r.dir, "checkout", "-q", "main")
			commit(t, r.dir, "feat: elsewhere", map[string]string{"a/main.go": "m\n", "b/main.go": "m\n"})
			testutil.Git(t, r.dir, "checkout", "-q", "job")
			testutil.Git(t, r.dir, "merge", "-q", "--no-edit", "main")
		}, keep: both},
		{name: "a merge resolving a conflict in its files by hand", change: func(t *testing.T, r *regradeRepo) {
			testutil.Git(t, r.dir, "checkout", "-q", "main")
			commit(t, r.dir, "feat: clash", map[string]string{"a/x.go": "other\n", "b/main.go": "m\n"})
			testutil.Git(t, r.dir, "checkout", "-q", "job")
			mergeConflict(t, r.dir, "main", map[string]string{"a/x.go": "resolved\n"})
		}, regrade: one, keep: two},
		{name: "a merge resolving a conflict elsewhere by hand", change: func(t *testing.T, r *regradeRepo) {
			commit(t, r.dir, "chore: notes", map[string]string{"notes.md": "job\n"})
			testutil.Git(t, r.dir, "checkout", "-q", "main")
			commit(t, r.dir, "chore: notes", map[string]string{"notes.md": "main\n", "a/main.go": "m\n"})
			testutil.Git(t, r.dir, "checkout", "-q", "job")
			mergeConflict(t, r.dir, "main", map[string]string{"notes.md": "both\n"})
		}, keep: both},
		{name: "graded HEAD not an ancestor", change: func(t *testing.T, r *regradeRepo) {
			testutil.Git(t, r.dir, "reset", "-q", "--hard", "HEAD~1")
			commit(t, r.dir, "feat: two, rewritten\n\nRotor-Ticket: 00009/02", map[string]string{"b/y.go": "y2\n"})
		}, regrade: both},
		{name: "no graded HEAD", change: func(*testing.T, *regradeRepo) {},
			heads:   func(r *regradeRepo) map[ticket.ID]string { return map[ticket.ID]string{rid(2): r.graded} },
			regrade: one, keep: two},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRegradeRepo(t)
			tc.change(t, r)
			var heads map[ticket.ID]string
			if tc.heads != nil {
				heads = tc.heads(r)
			}
			regrade, keep := r.regrade(t, heads)
			if !slices.Equal(regrade, tc.regrade) || !slices.Equal(keep, tc.keep) {
				t.Errorf("regrade %v, keep %v; want regrade %v, keep %v", regrade, keep, tc.regrade, tc.keep)
			}
		})
	}
}

// mergeConflict merges branch into the checked-out branch, which conflicts, and resolves it by
// hand with resolved.
func mergeConflict(t *testing.T, dir, branch string, resolved map[string]string) {
	t.Helper()
	if out, err := (gitx.Git{}).Run(t.Context(), dir, "merge", "-q", "--no-edit", branch); err == nil {
		t.Fatalf("merge of %s didn't conflict: %s", branch, out)
	}
	commit(t, dir, "Merge "+branch, resolved)
}

// A collected satisfied verdict is kept with the HEAD it was graded at; any other verdict clears
// the ticket's kept one.
func TestKeptVerdicts(t *testing.T) {
	p := newJobProject(t, 3)
	head := testutil.Git(t, p.root, "rev-parse", "rotor/00002-feat")
	p.step(t)
	// 02 was satisfied in an earlier round.
	testutil.WriteFile(t, p.root, ".rotor/graded/00002-02.json", `{"head":"`+head+`","round":1,"verdict":{}}`)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, failedVerdict)
	p.step(t)

	k, ok, err := grade.LoadKept(p.root, ftid(1))
	if err != nil || !ok {
		t.Fatalf("01 kept: %v, %v", ok, err)
	}
	if k.Head != head || k.Round != 1 || k.Verdict.Verdict != grade.Satisfied {
		t.Errorf("01 kept = %+v, want head %s round 1 satisfied", k, head)
	}
	for _, n := range []int{2, 3} {
		if _, ok, err := grade.LoadKept(p.root, ftid(n)); ok || err != nil {
			t.Errorf("%02d kept after %s: %v, %v", n, map[int]string{2: "needs_revision", 3: "failed"}[n], ok, err)
		}
	}
}
