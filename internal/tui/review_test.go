package tui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// reviewBoard is an action board, rotor's default reviewers and max_review_rounds 2, with four
// jobs in code review's states: 00011 in review with 2 of its 5 reviewers finished (security
// failed), 00012 in review with its judge running, 00013 back in progress after a send-back, and
// 00014 failed at review with a report.
func reviewBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{Config: config.Default("/repo")})
	root := b.root
	specs := map[int]string{
		11: "review-a---\nstatus: review\nbranch: rotor/00011-a\n---\n# Reviewing two of five\n",
		12: "review-b---\nstatus: review\nbranch: rotor/00012-b\n---\n# Judging\n",
		13: "review-c---\nstatus: in-progress\nattempts: 1\nbranch: rotor/00013-c\n---\n# Changes requested\n",
		14: "review-d---\nstatus: failed\nattempts: 1\nbranch: rotor/00014-d\n---\n# Failed at review\n",
	}
	for serial, s := range specs {
		slug, content, _ := strings.Cut(s, "---")
		testutil.WriteFile(t, root, "jobs/"+slug+"-"+job.FormatSerial(serial)+"/spec.md", "---"+content)
	}
	ev := func(ago time.Duration, serial int, from, to, detail string) events.Event {
		return events.Event{TS: now.Add(-ago), Ticket: job.FormatSerial(serial), From: from, To: to, Actor: "rotor", Detail: detail}
	}
	for _, e := range []events.Event{
		ev(3*time.Hour, 14, "ready", "in-progress", ""),
		ev(170*time.Minute, 14, "grading", "review", ""),
		ev(160*time.Minute, 14, "review", "in-progress", "changes requested, review round 1 (1/2 sent back): B1 Off by one"),
		ev(150*time.Minute, 14, "grading", "review", ""),
		ev(140*time.Minute, 14, "review", "in-progress", "changes requested, review round 2 (2/2 sent back): B1 Off by one"),
		ev(130*time.Minute, 14, "grading", "review", ""),
		ev(2*time.Hour, 14, "review", "failed", "changes requested after 2 review rounds sent back (max_review_rounds 2): B1 Off by one; see .rotor/reports/00014.json"),
		ev(time.Hour, 13, "ready", "in-progress", ""),
		ev(50*time.Minute, 13, "grading", "review", ""),
		ev(40*time.Minute, 13, "review", "in-progress", "changes requested, review round 1 (1/2 sent back): B1 Off by one"),
		ev(30*time.Minute, 11, "grading", "review", ""),
		ev(20*time.Minute, 12, "grading", "review", ""),
	} {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	record := func(serial int, name string, r review.Record) {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, root, "state/reviewers/"+job.FormatSerial(serial)+"-"+name+".json", string(data))
	}
	record(11, "correctness", review.Record{Round: 1, SHA: "abc", State: review.Done})
	record(11, "security", review.Record{Round: 1, SHA: "abc", State: review.GaveUp, Problem: "no findings written"})
	for _, name := range []string{"tests", "design"} {
		record(11, name, review.Record{Round: 1, SHA: "abc", State: review.Running, Terminal: "t9"})
	}
	record(11, "performance", review.Record{Round: 1, Waiting: "no free slot in 1..4"})
	for _, d := range config.DefaultReviewers {
		record(12, d.Name, review.Record{Round: 1, SHA: "def", State: review.Done})
	}
	record(12, review.Judge, review.Record{Round: 1, SHA: "def", State: review.Running, Terminal: "t8"})
	report := func(serial int, rep review.Report) {
		data, err := json.Marshal(rep)
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, root, "state/reports/"+job.FormatSerial(serial)+".json", string(data))
	}
	blocking := review.Finding{ID: "B1", Reviewer: "correctness", Severity: review.Blocking, Title: "Off by one in the pager", File: "pager.go", Line: 41, Evidence: "TestPager fails"}
	report(13, review.Report{Verdict: review.ChangesRequested, SHA: "aaa", Round: 1, Findings: []review.Finding{blocking}})
	report(14, review.Report{Verdict: review.ChangesRequested, SHA: "bbb", Round: 3, Reviewers: []review.ReviewerStatus{
		{Name: "correctness", Status: review.Reported}, {Name: "security", Status: review.Reported},
		{Name: "tests", Status: review.Failed, Problem: "invalid findings: not JSON"},
		{Name: "docs", Status: review.Skipped},
	}, Findings: []review.Finding{
		blocking,
		{ID: "A1", Reviewer: "design", Severity: review.Advisory, Title: "Name the pager's state", File: "pager.go"},
		{ID: "P1", Reviewer: "security", Severity: review.PreExisting, Title: "Token logged at debug", Concern: "00001/09"},
		{ID: "R1", Reviewer: "tests", Severity: review.Rejected, Title: "Style nit", Reason: "not a defect"},
		{ID: "R2", Reviewer: "tests", Severity: review.Rejected, Title: "Another nit", Reason: "not a defect"},
	}})
	b.reload(t)
	return b
}

// The review states on cards: reviewing 2/5 (a failed reviewer counts as finished), judging,
// changes requested with the send-backs used, and failed.
func TestGoldenReviewCards(t *testing.T) {
	b := reviewBoard(t)
	var out strings.Builder
	for _, serial := range []int{11, 12, 13, 14} {
		for _, l := range b.jobCard(b.files.Jobs[serial], 48) {
			out.WriteString(l + "\n")
		}
		out.WriteString("\n")
	}
	golden(t, "review_cards", out.String())
	plain := ansi.Strip(out.String())
	for _, w := range []string{"● reviewing 2/5 · ⚠ no free slot in 1..4", "● judging", "◆ changes requested (round 1/2)", "✗ failed"} {
		if !strings.Contains(plain, w) {
			t.Errorf("cards lack %q:\n%s", w, plain)
		}
	}
}

// A job failed at review is under Needs you, its callout naming the round, with W waive and R
// retry; a job in review whose reviewer failed is not.
func TestGoldenReviewFailedCallout(t *testing.T) {
	b := reviewBoard(t)
	b.pickJob(t, 14)
	out := b.Render()
	checkSize(t, out, 140, 36)
	golden(t, "review_failed", out)
	pane := strings.Join(paneLines(t, out, "─ 00014"), "\n")
	for _, w := range []string{"failed at review round 3: changes requested after 2 review rounds sent back", "R retry · W waive · e report"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
	if c, ok := b.jobCallout(b.files.Jobs[11]); ok {
		t.Errorf("a failed reviewer is a callout: %+v", c)
	}
	for _, serial := range []int{11, 12, 13} {
		if _, ok := b.jobCallout(b.files.Jobs[serial]); ok {
			t.Errorf("job %05d has a callout", serial)
		}
	}
	needs := ""
	for _, g := range b.sections() {
		if strings.Contains(g.title, "Needs") {
			for _, f := range g.cards {
				needs += f.ID() + " "
			}
		}
	}
	if needs != "00014 " {
		t.Errorf("Needs you = %q, want 00014", needs)
	}
}

// tab shows the last report's findings by severity, rejected ones only counted, and each
// reviewer's status.
func TestGoldenReviewExpanded(t *testing.T) {
	b := reviewBoard(t)
	b.pickJob(t, 14)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	out := b.Render()
	checkSize(t, out, 140, 44)
	golden(t, "review_expanded", out)
	pane := strings.Join(paneLines(t, out, "─ 00014"), "\n")
	for _, w := range []string{"Review   ✓ correctness reported", "✗ tests failed: invalid findings: not JSON",
		"○ docs skipped: no change matches when",
		"Report   changes requested · round 3 · 1 blocking, 1 advisory, 1 pre-", "         existing, 2 rejected; failed: tests", "state/reports/00014.json",
		"Blocking", "B1 Off by one in the pager (correctness, pager.go:41)", "Advisory", "A1 Name the pager's state (design, pager.go)",
		"Pre-existing", "P1 Token logged at debug (security)", "2 rejected"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
	if strings.Contains(pane, "Style nit") {
		t.Errorf("rejected finding listed:\n%s", pane)
	}
}

// A job in review shows each reviewer's status this round in the expanded pane: a failed one
// there, not as a callout.
func TestReviewExpandedInReview(t *testing.T) {
	b := reviewBoard(t)
	b.pickJob(t, 11)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	pane := strings.Join(paneLines(t, b.Render(), "─ 00011"), "\n")
	for _, w := range []string{"Review   round 1 · ● reviewing 2/5", "✓ correctness reported", "✗ security failed: no findings written",
		"● tests running", "● design running", "⚠ performance waits: no free slot in 1..4"} {
		if !strings.Contains(pane, w) {
			t.Errorf("pane lacks %q:\n%s", w, pane)
		}
	}
	if strings.Contains(pane, "┃") {
		t.Errorf("in-review job has a callout:\n%s", pane)
	}
	b.pickJob(t, 12)
	pane = strings.Join(paneLines(t, b.Render(), "─ 00012"), "\n")
	if !strings.Contains(pane, "✓ performance reported") || !strings.Contains(pane, "● judge running") {
		t.Errorf("judging pane:\n%s", pane)
	}
}

// A skipped reviewer counts as finished on the card and has its own line in the expanded pane.
func TestReviewSkippedReviewer(t *testing.T) {
	b := reviewBoard(t)
	b.files.Reviews[11].Records["design"] = review.Record{Round: 1, SHA: "abc", State: review.Skipped}
	if got := ansi.Strip(b.reviewState(b.files.Jobs[11])); !strings.HasPrefix(got, "● reviewing 3/5") {
		t.Errorf("card state = %q", got)
	}
	b.pickJob(t, 11)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	if pane := strings.Join(paneLines(t, b.Render(), "─ 00011"), "\n"); !strings.Contains(pane, "○ design skipped: no change matches when") {
		t.Errorf("pane:\n%s", pane)
	}
}

// A judge waiting for a slot shows on the card and in the expanded pane.
func TestReviewJudgeWaitsForSlot(t *testing.T) {
	b := reviewBoard(t)
	b.files.Reviews[12].Records[review.Judge] = review.Record{Round: 1, Waiting: "no free slot in 1..2"}
	if got := ansi.Strip(b.reviewState(b.files.Jobs[12])); got != "● judging · ⚠ no free slot in 1..2" {
		t.Errorf("card state = %q", got)
	}
	b.pickJob(t, 12)
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	if pane := strings.Join(paneLines(t, b.Render(), "─ 00012"), "\n"); !strings.Contains(pane, "⚠ judge waits: no free slot in 1..2") {
		t.Errorf("pane:\n%s", pane)
	}
}

// W on a job failed at review asks for the reason and waives it to merging; on a job in another
// status there is no hint and the key does nothing.
func TestWaiveKey(t *testing.T) {
	b := reviewBoard(t)
	b.pickJob(t, 14)
	if hints := b.actionHints(); !slices.Contains(hints, "W waive") || !slices.Contains(hints, "e report") {
		t.Errorf("hints %v", hints)
	}
	b.keys(t, "W")
	if b.mode != modeWaive {
		t.Fatal("W: no waive form")
	}
	if s := b.screen(); !strings.Contains(s, "waive review of 00014 Failed at review") {
		t.Errorf("form:\n%s", s)
	}
	b.keys(t, "ctrl+s")
	if b.mode != modeWaive || !strings.Contains(b.screen(), "give a reason") {
		t.Fatal("empty reason accepted")
	}
	b.typeText(t, "The pager is never past page 40.")
	b.keys(t, "ctrl+s")
	if b.mode != modeBoard {
		t.Fatal("form still open")
	}
	b.wantNotice(t, "00014: failed → merging (review waived, 1 blocking finding)", false)
	f, err := job.Find(b.root, 14)
	if err != nil || f.Status != ticket.Merging {
		t.Fatalf("job = %+v, %v", f, err)
	}
	evs, _ := events.Read(b.root)
	if last := evs[len(evs)-1]; last.Detail != "waived: The pager is never past page 40." || last.Actor != "human" {
		t.Errorf("event = %+v", last)
	}

	// In progress after a send-back: no hint, and W does nothing.
	b.reload(t)
	b.pickJob(t, 13)
	if hints := b.actionHints(); slices.Contains(hints, "W waive") || slices.Contains(hints, "e report") {
		t.Errorf("in-progress hints %v", hints)
	}
	b.keys(t, "W")
	if b.mode != modeBoard {
		t.Error("waive form for an in-progress job")
	}
	b.wantNotice(t, "only a job in review, or failed at review, can be waived", true)
	if f, _ := job.Find(b.root, 13); f.Status != ticket.InProgress {
		t.Errorf("job 00013 is %s", f.Status)
	}
	// In review: offered.
	b.pickJob(t, 11)
	if hints := b.actionHints(); !slices.Contains(hints, "W waive") {
		t.Errorf("in-review hints %v", hints)
	}
}

func TestWaiveKeyReadOnly(t *testing.T) {
	b := reviewBoard(t)
	b.opts.ReadOnly = true
	b.pickJob(t, 14)
	b.keys(t, "W")
	if b.mode != modeBoard {
		t.Fatal("waive form on a read-only board")
	}
	b.wantNotice(t, "W: read-only board", true)
}

// e opens the review report of a job failed at review or in review, and a spike keeps its own.
func TestReportKeyOpensReviewReport(t *testing.T) {
	b := reviewBoard(t)
	var opened []string
	b.opts.Edit = func(path string) tea.Cmd {
		opened = append(opened, path)
		return nil
	}
	b.pickJob(t, 14)
	b.keys(t, "e")
	if want := review.ReportPath(b.root, 14); len(opened) != 1 || opened[0] != want {
		t.Fatalf("e opened %q, want %s", opened, want)
	}
	// A job in review with no report yet has nothing to open.
	b.pickJob(t, 11)
	if slices.Contains(b.actionHints(), "e report") {
		t.Errorf("hints offer a report with none: %v", b.actionHints())
	}
}
