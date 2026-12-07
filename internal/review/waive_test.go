package review_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// Waiving a job mid-round moves it to merging, closes its reviewers' tabs, removes their
// worktrees and records, and records the waiver on the report.
func TestWaiveStopsReview(t *testing.T) {
	p := newProject(t, "correctness", "security")
	p.step(t) // both reviewers start
	if got := p.names(t); len(got) != 2 {
		t.Fatalf("agents = %v", got)
	}
	if len(p.reviewWorktrees(t)) == 0 {
		t.Fatal("no review worktrees")
	}
	res, err := action.WaiveJob(t.Context(), p.root, ticket.Human, serial, "shipping the hotfix", p.stage())
	if err != nil {
		t.Fatal(err)
	}
	if p.status(t) != ticket.Merging || len(res.Stopped) != 0 {
		t.Fatalf("status %s, result %s", p.status(t), res)
	}
	if got := p.names(t); len(got) != 0 {
		t.Errorf("agents left: %v", got)
	}
	if got := p.reviewWorktrees(t); len(got) != 0 {
		t.Errorf("review worktrees left: %v", got)
	}
	for _, tab := range p.tabs() {
		if strings.HasPrefix(tab, "r-") || strings.HasPrefix(tab, "j-") {
			t.Errorf("tab left: %s", tab)
		}
	}
	if _, err := os.Stat(review.RecordPath(p.root, serial, "correctness")); !os.IsNotExist(err) {
		t.Errorf("record left: %v", err)
	}
	rep, ok, err := review.LoadReport(p.root, serial)
	if err != nil || !ok || rep.Waived == nil || rep.Waived.Reason != "shipping the hotfix" {
		t.Errorf("report = %+v, %v, %v", rep, ok, err)
	}
}

// Waive keeps the last report and adds the waiver; with no report it writes one holding only it.
func TestWaive(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if err := review.Waive(root, 4, "why", at); err != nil {
		t.Fatal(err)
	}
	rep, ok, err := review.LoadReport(root, 4)
	if err != nil || !ok || rep.Waived == nil || !rep.Waived.At.Equal(at) || rep.Findings == nil || rep.Verdict != "" {
		t.Fatalf("report = %+v, %v, %v", rep, ok, err)
	}
	testutil.WriteFile(t, root, ".rotor/reports/00005.json", `{"verdict": "changes_requested", "sha": "abc", "round": 2, "reviewers": [], "findings": [{"id": "B1", "severity": "blocking", "title": "T", "evidence": "e"}]}`)
	if err := review.Waive(root, 5, "why", at); err != nil {
		t.Fatal(err)
	}
	rep, _, _ = review.LoadReport(root, 5)
	if rep.Verdict != review.ChangesRequested || rep.Round != 2 || len(rep.With(review.Blocking)) != 1 || rep.Waived.Reason != "why" {
		t.Errorf("report = %+v", rep)
	}
}
