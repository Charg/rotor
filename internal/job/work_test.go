package job_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// workRepo is a git repository with job 00003 in progress on branch feat (cut from HEAD), its
// tickets 01 (done), 02 and 03 (ready), and job 00004 in progress with ticket 01 ready.
func workRepo(t *testing.T, jobStatus ticket.Status) string {
	t.Helper()
	root := testutil.GitRepo(t)
	testutil.WriteFile(t, root, "jobs/demo-00003/spec.md",
		fmt.Sprintf("---\nstatus: %s\nbranch: \"feat\"\n---\n# Demo\n", jobStatus))
	for n, s := range []ticket.Status{ticket.Done, ticket.Ready, ticket.Ready} {
		testutil.WriteFile(t, root, fmt.Sprintf("jobs/demo-00003/issues/%02d-t.md", n+1),
			fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n---\n", n+1, s))
	}
	testutil.WriteFile(t, root, "jobs/other-00004/spec.md", "---\nstatus: in-progress\nbranch: \"other\"\n---\n# Other\n")
	testutil.WriteFile(t, root, "jobs/other-00004/issues/01-t.md", "---\ntitle: O1\nstatus: ready\n---\n")
	testutil.Git(t, root, "branch", "feat")
	testutil.Git(t, root, "branch", "other")
	return root
}

func commitOn(t *testing.T, root, branch, msg string) {
	t.Helper()
	testutil.Git(t, root, "checkout", "-q", branch)
	testutil.Git(t, root, "commit", "-q", "--allow-empty", "-m", msg)
	testutil.Git(t, root, "checkout", "-q", "-")
}

func ticketStatus(t *testing.T, root string, id ticket.ID) ticket.Status {
	t.Helper()
	tk, err := ticket.Find(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return tk.Status
}

func TestTicketDone(t *testing.T) {
	ctx := t.Context()
	root := workRepo(t, ticket.InProgress)
	id2 := ticket.ID{Job: 3, Number: 2}

	if _, err := job.TicketDone(ctx, gitx.Git{}, root, root, 3, 2); err == nil || !strings.Contains(err.Error(), "Rotor-Ticket: 00003/02") {
		t.Fatalf("done without a commit: err = %v", err)
	}
	// A trailer naming another ticket, or only in the subject, doesn't count.
	commitOn(t, root, "feat", "ticket 00003/02\n\nRotor-Ticket: 00003/03")
	commitOn(t, root, "other", "other\n\nRotor-Ticket: 00003/02")
	if _, err := job.TicketDone(ctx, gitx.Git{}, root, root, 3, 2); err == nil {
		t.Fatal("done with a trailer for another ticket or on another branch: want an error")
	}
	if got := ticketStatus(t, root, id2); got != ticket.Ready {
		t.Fatalf("refused done moved the ticket to %s", got)
	}

	commitOn(t, root, "feat", "feat: two\n\nRotor-Ticket: 00003/02")
	ev, err := job.TicketDone(ctx, gitx.Git{}, root, root, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	sha := testutil.Git(t, root, "rev-parse", "feat")
	if ev.Ticket != "00003/02" || ev.From != "ready" || ev.To != "done" || ev.Actor != "worker" || ev.Detail != "commit "+sha {
		t.Errorf("event = %+v", ev)
	}
	if got := ticketStatus(t, root, id2); got != ticket.Done {
		t.Errorf("ticket 02 is %s, want done", got)
	}
}

func TestTicketDoneRefuses(t *testing.T) {
	ctx := t.Context()
	root := workRepo(t, ticket.InProgress)
	commitOn(t, root, "feat", "all\n\nRotor-Ticket: 00003/01\nRotor-Ticket: 00003/09")
	for _, tc := range []struct {
		name string
		n    int
		want string
	}{
		{"done ticket", 1, "is done, not ready"},
		{"missing ticket", 9, "has no ticket 09"},
	} {
		if _, err := job.TicketDone(ctx, gitx.Git{}, root, root, 3, tc.n); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}

	root = workRepo(t, ticket.Grading)
	commitOn(t, root, "feat", "two\n\nRotor-Ticket: 00003/02")
	if _, err := job.TicketDone(ctx, gitx.Git{}, root, root, 3, 2); err == nil || !strings.Contains(err.Error(), "is grading") {
		t.Errorf("feature not in progress: err = %v", err)
	}
}

func TestSubmit(t *testing.T) {
	root := workRepo(t, ticket.InProgress)
	if _, err := job.Submit(t.Context(), gitx.Git{}, root, root, 3); err == nil || !strings.Contains(err.Error(), "write the result") {
		t.Fatalf("submit without a result: err = %v", err)
	}
	testutil.WriteFile(t, root, "state/results/00003.md", "result\n")
	if _, err := job.Submit(t.Context(), gitx.Git{}, root, root, 3); err == nil || !strings.Contains(err.Error(), "02 is ready, 03 is ready") {
		t.Fatalf("submit with tickets open: err = %v", err)
	}
	for _, n := range []int{2, 3} {
		testutil.WriteFile(t, root, fmt.Sprintf("jobs/demo-00003/issues/%02d-t.md", n), "---\nstatus: done\n---\n")
	}
	ev, err := job.Submit(t.Context(), gitx.Git{}, root, root, 3)
	if err != nil {
		t.Fatal(err)
	}
	if ev != (events.Event{TS: ev.TS, Ticket: "00003", From: "in-progress", To: "grading", Actor: "worker"}) {
		t.Errorf("event = %+v", ev)
	}
}

func TestSubmitTicketless(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.WriteFile(t, root, "jobs/crash-00005/spec.md",
		"---\nstatus: in-progress\nkind: bug\nbranch: \"fix\"\n---\n# Crash\n\n## Reproduction\n\nRun it.\n")
	testutil.WriteFile(t, root, "state/results/00005.md", "result\n")
	testutil.Git(t, root, "branch", "fix")
	commitOn(t, root, "fix", "test: a ticket trailer is not the bare serial\n\nRotor-Ticket: 00005/01")
	if _, err := job.Submit(t.Context(), gitx.Git{}, root, root, 5); err == nil || !strings.Contains(err.Error(), `"Rotor-Ticket: 00005"`) {
		t.Fatalf("submit without a bare-serial commit: err = %v", err)
	}
	f, err := job.Find(root, 5)
	if err != nil || f.Status != ticket.InProgress {
		t.Fatalf("refused submit left the bug %v, %v", f.Status, err)
	}
	commitOn(t, root, "fix", "fix: the crash\n\nRotor-Ticket: 00005")
	ev, err := job.Submit(t.Context(), gitx.Git{}, root, root, 5)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Ticket != "00005" || ev.From != "in-progress" || ev.To != "grading" {
		t.Errorf("event = %+v", ev)
	}
}

func TestSubmitSpike(t *testing.T) {
	root := testutil.GitRepo(t)
	testutil.WriteFile(t, root, "jobs/why-00006/spec.md",
		"---\nstatus: in-progress\nkind: spike\nbranch: \"spike\"\n---\n# Why\n\n## Questions\n\n1. Why?\n")
	testutil.Git(t, root, "branch", "spike")
	if _, err := job.Submit(t.Context(), gitx.Git{}, root, root, 6); err == nil || !strings.Contains(err.Error(), "result") {
		t.Fatalf("submit without a result: err = %v", err)
	}
	testutil.WriteFile(t, root, "state/results/00006.md", "report\n")
	ev, err := job.Submit(t.Context(), gitx.Git{}, root, root, 6)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Ticket != "00006" || ev.From != "in-progress" || ev.To != "grading" {
		t.Errorf("event = %+v", ev)
	}
}

func TestJobNeverReadyToDone(t *testing.T) {
	if err := job.Check("", ticket.Ready, ticket.Done, ticket.Worker); err == nil {
		t.Error("a feature moved ready → done")
	}
	if err := ticket.Check(ticket.Ready, ticket.Done, ticket.Worker); err != nil {
		t.Errorf("a worker can't check off a ticket: %v", err)
	}
	if err := ticket.Check(ticket.Ready, ticket.Done, ticket.Human); err == nil {
		t.Error("a human checked off a ticket")
	}
}

func TestOrderedAndTouches(t *testing.T) {
	mk := func(n int, s ticket.Status, extra string) *ticket.Ticket {
		tt, err := ticket.Parse(ticket.ID{Job: 7, Number: n}, "demo", "x", "x.md",
			fmt.Appendf(nil, "---\nstatus: %s\n%s\n---\n", s, extra))
		if err != nil {
			t.Fatal(err)
		}
		return tt
	}
	f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: ready\n---\n"), []*ticket.Ticket{
		mk(1, ticket.Done, `touches: ["a/**"]`),
		mk(2, ticket.Ready, `blocked_by: ["04"]`+"\n"+`touches: ["b/**", "a/**"]`),
		mk(3, ticket.Ready, `blocked_by: ["01", "00009/01"]`),
		mk(4, ticket.Ready, `blocked_by: ["03"]`+"\n"+`touches: ["c"]`),
		mk(5, ticket.Ready, `blocked_by: ["06"]`),
		mk(6, ticket.Ready, `blocked_by: ["05"]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, tt := range f.Ordered() {
		got = append(got, tt.ID.Number)
	}
	if fmt.Sprint(got) != "[3 4 2 5 6]" {
		t.Errorf("Ordered = %v, want [3 4 2 5 6]", got)
	}
	if got := f.Touches(); fmt.Sprint(got) != "[a/** b/** c]" {
		t.Errorf("Touches = %v", got)
	}
}

// A job with no tickets declares its touches in the spec; one with tickets uses its tickets'.
func TestSpecTouches(t *testing.T) {
	tk, err := ticket.Parse(ticket.ID{Job: 7, Number: 1}, "demo", "x", "x.md",
		[]byte("---\nstatus: ready\ntouches: [\"t/**\"]\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		spec    string
		tickets []*ticket.Ticket
		want    string
	}{
		{"ticketless with spec touches", `touches: ["a/**", "b.go"]`, nil, "[a/** b.go]"},
		{"tickets ignore spec touches", `touches: ["a/**"]`, []*ticket.Ticket{tk}, "[t/**]"},
		{"ticketless without spec touches", "kind: chore", nil, "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: ready\n"+tc.spec+"\n---\n"), tc.tickets)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(f.Touches()); got != tc.want {
				t.Errorf("Touches = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTicketCommits(t *testing.T) {
	ctx := t.Context()
	root := workRepo(t, ticket.InProgress)
	id := ticket.ID{Job: 3, Number: 2}
	if shas, err := job.TicketCommits(ctx, gitx.Git{}, root, "feat", id); err != nil || len(shas) != 0 {
		t.Fatalf("no commits: %q, %v", shas, err)
	}
	commitOn(t, root, "feat", "first\n\nRotor-Ticket: 00003/02")
	first := testutil.Git(t, root, "rev-parse", "feat")
	commitOn(t, root, "feat", "other\n\nRotor-Ticket: 00003/03")
	commitOn(t, root, "feat", "revision\n\nRotor-Ticket: 00003/02")
	second := testutil.Git(t, root, "rev-parse", "feat")
	shas, err := job.TicketCommits(ctx, gitx.Git{}, root, "feat", id)
	if err != nil || len(shas) != 2 || shas[0] != second || shas[1] != first {
		t.Errorf("commits = %q, %v; want [%s %s]", shas, err, second, first)
	}
}

func TestConclusion(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"present", "# Report\n\n## Answers\n\nYes.\n\n## Conclusion\n\nDo it in two steps.\nThen stop.\n\n## Notes\n\nx\n",
			"Do it in two steps.\nThen stop."},
		{"last", "## Conclusion\n\nNo.\n", "No."},
		{"absent", "# Report\n\n## Answers\n\nYes.\n", ""},
		{"empty", "## Conclusion\n\n## Notes\n", ""},
		{"fenced", "```\n## Conclusion\nfake\n```\n", ""},
	} {
		if got := job.Conclusion([]byte(tc.in)); got != tc.want {
			t.Errorf("%s: Conclusion = %q, want %q", tc.name, got, tc.want)
		}
	}
}
