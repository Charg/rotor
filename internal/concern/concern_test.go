package concern_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/concern"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// project returns a main checkout with features 00001 and 00004 (and a stray 00002 dir without a
// spec), so the inbox's serial is 00005.
func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	testutil.WriteFile(t, root, ".scratch/rotor-00001/spec.md", "# Rotor\n")
	testutil.WriteFile(t, root, ".scratch/rotor-00001/issues/01-a.md", "---\ntitle: A\nstatus: done\n---\n")
	testutil.Mkdir(t, root, ".scratch", "loose-00002")
	testutil.WriteFile(t, root, ".scratch/feat-00004/spec.md", "---\nstatus: in-progress\nbranch: \"rotor/00004-feat\"\n---\n\n# Feat\n")
	return root
}

func load(t *testing.T, root string) *feature.Feature {
	t.Helper()
	s, err := feature.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range s.Problems {
		t.Errorf("problem: %v", p)
	}
	return concern.Inbox(s)
}

func TestRaiseCreatesInboxThenAppends(t *testing.T) {
	root := project(t)
	if load(t, root) != nil {
		t.Fatal("inbox before the first concern")
	}
	c, err := concern.Raise(root, concern.Request{
		Title: "Flaky  lock\ntest", Body: "It times out.\n", Touches: []string{"internal/lock/**"},
		RaisedBy: "00004/02", Branch: "rotor/00004-feat", Actor: ticket.Worker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.ID.String() != "00005/01" || c.Title != "Flaky lock test" || c.Status != ticket.Draft ||
		c.RaisedBy != "00004/02" || c.RaisedBranch != "rotor/00004-feat" || len(c.Touches) != 1 {
		t.Errorf("concern %+v", c)
	}
	if want := filepath.Join(root, ".scratch/inbox-00005/issues/01-flaky-lock-test.md"); c.Path != want {
		t.Errorf("path %s, want %s", c.Path, want)
	}
	if !strings.Contains(string(c.Body), "# Flaky lock test\n\nIt times out.\n") {
		t.Errorf("body %q", c.Body)
	}
	inbox := load(t, root)
	if inbox == nil || inbox.Serial != 5 || inbox.Slug != concern.Slug || inbox.Status != ticket.Draft {
		t.Fatalf("inbox %+v", inbox)
	}
	spec, err := os.ReadFile(filepath.Join(inbox.Dir, feature.SpecFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spec), "The planner groups concerns") {
		t.Errorf("inbox spec doesn't name the planner:\n%s", spec)
	}

	c2, err := concern.Raise(root, concern.Request{Title: "Docs", Actor: ticket.Human})
	if err != nil {
		t.Fatal(err)
	}
	if c2.ID.String() != "00005/02" || c2.RaisedBy != "" {
		t.Errorf("second concern %+v", c2)
	}
	if got := concern.Open(load(t, root)); len(got) != 2 {
		t.Errorf("open %d concerns, want 2", len(got))
	}
	evs, err := events.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || evs[0].Ticket != "00005/01" || evs[0].To != "draft" || evs[0].From != "" ||
		evs[0].Actor != "worker" || evs[0].Detail != "concern raised by 00004/02" {
		t.Errorf("events %+v", evs)
	}
}

func TestRaiseConcurrentGetsDistinctNumbers(t *testing.T) {
	root := project(t)
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			c, err := concern.Raise(root, concern.Request{Title: fmt.Sprintf("c%d", i), Actor: ticket.Worker})
			errs[i] = err
			if c != nil {
				ids[i] = c.ID.String()
			}
		})
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if seen[ids[i]] {
			t.Errorf("duplicate id %s", ids[i])
		}
		seen[ids[i]] = true
	}
	inbox := load(t, root)
	if inbox == nil || len(inbox.Tickets) != n {
		t.Fatalf("inbox %+v", inbox)
	}
	dirs, _ := filepath.Glob(filepath.Join(root, ".scratch", "inbox-*"))
	if len(dirs) != 1 {
		t.Errorf("inbox dirs %v", dirs)
	}
}

func TestRaiseFullInbox(t *testing.T) {
	root := project(t)
	testutil.WriteFile(t, root, ".scratch/inbox-00007/spec.md", "---\nstatus: draft\nkind: inbox\n---\n# Inbox\n")
	testutil.WriteFile(t, root, ".scratch/inbox-00007/issues/99-last.md", "---\ntitle: Last\nstatus: done\n---\n")
	_, err := concern.Raise(root, concern.Request{Title: "One more", Actor: ticket.Worker})
	if err == nil || !strings.Contains(err.Error(), "concern inbox (feature 00007) is full") {
		t.Fatalf("err %v", err)
	}
}

func TestRaiseRejectsEmptyTitle(t *testing.T) {
	if _, err := concern.Raise(project(t), concern.Request{Title: " \n"}); err == nil {
		t.Fatal("raised an empty concern")
	}
}

func TestResolve(t *testing.T) {
	root := project(t)
	if _, err := concern.Resolve(root, ticket.Human, 1, "x"); err == nil {
		t.Error("resolved with no inbox")
	}
	if _, err := concern.Raise(root, concern.Request{Title: "Thing", Actor: ticket.Worker}); err != nil {
		t.Fatal(err)
	}
	if _, err := concern.Resolve(root, ticket.Worker, 1, "mine"); err == nil {
		t.Error("a worker resolved a concern")
	}
	if _, err := concern.Resolve(root, ticket.Human, 1, " "); err == nil {
		t.Error("resolved with an empty note")
	}
	ev, err := concern.Resolve(root, ticket.Human, 1, "Went to feature 00009.")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Ticket != "00005/01" || ev.From != "draft" || ev.To != "done" || ev.Detail != "concern resolved: Went to feature 00009." {
		t.Errorf("event %+v", ev)
	}
	c, err := ticket.Find(root, ticket.ID{Feature: 5, Number: 1})
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != ticket.Done || !strings.HasSuffix(string(c.Body), "## Resolution\n\nWent to feature 00009.\n") {
		t.Errorf("concern %s:\n%s", c.Status, c.Body)
	}
	if _, err := concern.Resolve(root, ticket.Human, 1, "again"); err == nil {
		t.Error("resolved twice")
	}
	if len(concern.Open(load(t, root))) != 0 {
		t.Error("resolved concern still open")
	}
}

func TestCheckOnlyResolves(t *testing.T) {
	if err := concern.Check(ticket.Draft, ticket.Ready, ticket.Human); err == nil {
		t.Error("concern readied")
	}
	if err := concern.Check(ticket.Draft, ticket.Done, ticket.Human); err != nil {
		t.Error(err)
	}
}

func TestIsInbox(t *testing.T) {
	root := project(t)
	if _, err := concern.Raise(root, concern.Request{Title: "Thing"}); err != nil {
		t.Fatal(err)
	}
	for serial, want := range map[int]bool{5: true, 4: false, 42: false} {
		got, err := concern.IsInbox(root, serial)
		if err != nil || got != want {
			t.Errorf("IsInbox(%d) = %v, %v; want %v", serial, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".scratch/inbox-00005/spec.md")); err != nil {
		t.Error(err)
	}
}
