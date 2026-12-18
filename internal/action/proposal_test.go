package action_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// spikeData is a data directory with done spike 00003 keeping proposals P1, P2 (after P1) and P3
// (after P1 and P2), and draft feature 00005.
func spikeData(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	testutil.WriteFile(t, data, "jobs/why-00003/spec.md", "---\nstatus: done\nkind: spike\n---\n# Why\n\n## Questions\n\n1. Why?\n")
	testutil.WriteFile(t, data, "jobs/why-00003/report.md", "## Conclusion\n\nThree steps.\n")
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P1-split-parser.md",
		"---\nkind: chore\ntitle: Split the parser\ntouches: [\"internal/parse/**\"]\nstatus: open\n---\n\n## Problem\n\nIt is big.\n")
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P2-fix-crash.md",
		"---\nkind: bug\ntitle: Fix the crash\nafter: [P1]\nstatus: open\n---\n\n## Reproduction\n\nRun it.\n")
	testutil.WriteFile(t, data, "jobs/why-00003/proposals/P3-more.md",
		"---\ntitle: More\nafter: [P1, P2]\nstatus: open\n---\n\nBody.\n")
	testutil.WriteFile(t, data, "jobs/feat-00005/spec.md", "---\nstatus: draft\n---\n# Feat\n")
	return data
}

func id(t *testing.T, s string) proposal.ID {
	t.Helper()
	v, err := proposal.ParseID(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestProposalTriager(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, ""},
		{map[string]string{"ROTOR_ROLE": "planner"}, ""},
		{map[string]string{"ROTOR_ROLE": "shaper"}, ""},
		{map[string]string{"ROTOR_ROLE": "mgmt"}, "$ROTOR_ROLE is mgmt"},
		{map[string]string{"ROTOR_ROLE": "director"}, "$ROTOR_ROLE is director"},
		{map[string]string{"ROTOR_JOB": "00004"}, "$ROTOR_JOB is set"},
		{map[string]string{"ROTOR_GRADING": "00004"}, "$ROTOR_GRADING is set"},
	} {
		err := action.ProposalTriager(func(k string) string { return tc.env[k] })
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%v: err = %v, want %q", tc.env, err, tc.want)
		}
	}
}

func TestCloseReopenProposal(t *testing.T) {
	data := spikeData(t)
	if _, err := action.CloseProposal(data, ticket.Human, id(t, "00003/P1"), "split", []int{5, 9}); err == nil ||
		!strings.Contains(err.Error(), "00009") {
		t.Errorf("close with a missing job: %v", err)
	}
	if f, _ := job.Find(data, 5); f.Origin != "" {
		t.Errorf("origin set by a refused close: %q", f.Origin)
	}
	if _, err := action.ReopenProposal(data, ticket.Human, id(t, "00003/P1")); err == nil || !strings.Contains(err.Error(), "is open, not closed") {
		t.Errorf("reopen an open proposal: %v", err)
	}
	p, err := action.CloseProposal(data, ticket.Human, id(t, "00003/P1"), "folded into 00005", []int{5})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != proposal.Closed || p.Outcome != "folded into 00005" {
		t.Errorf("closed = %+v", p)
	}
	f, _ := job.Find(data, 5)
	if f.Origin != "00003/P1" || f.Status != ticket.Draft {
		t.Errorf("job 00005: origin %q, %s", f.Origin, f.Status)
	}
	if _, err := action.CloseProposal(data, ticket.Human, id(t, "00003/P1"), "again", nil); err == nil || !strings.Contains(err.Error(), "is closed, not open") {
		t.Errorf("close twice: %v", err)
	}
	if _, err := action.CloseProposal(data, ticket.Human, id(t, "00003/P7"), "x", nil); err == nil || !strings.Contains(err.Error(), "has no proposal P7") {
		t.Errorf("close a missing proposal: %v", err)
	}
	if _, err := action.CloseProposal(data, ticket.Human, id(t, "00005/P1"), "x", nil); err == nil || !strings.Contains(err.Error(), "only a spike has proposals") {
		t.Errorf("close a feature's proposal: %v", err)
	}

	if _, err := action.ReopenProposal(data, ticket.Human, id(t, "00003/P1")); err != nil {
		t.Fatal(err)
	}
	ps, _ := action.ListProposals(data, 3, false)
	if len(ps) != 1 || len(ps[0].Proposals) != 3 {
		t.Errorf("open after reopen = %+v", ps)
	}
	evs, err := events.Read(data)
	if err != nil {
		t.Fatal(err)
	}
	var details []string
	for _, e := range evs {
		details = append(details, e.Ticket+" "+e.Detail)
	}
	for _, want := range []string{
		"00005 origin: proposal 00003/P1",
		"00003/P1 proposal closed: folded into 00005 (jobs 00005)",
		"00003/P1 proposal reopened (was: folded into 00005)",
	} {
		if !slices.Contains(details, want) {
			t.Errorf("events lack %q: %q", want, details)
		}
	}
}

func TestDraftProposal(t *testing.T) {
	data := spikeData(t)
	// P3 first: neither proposal it comes after is drafted, so the body names both.
	f3, err := action.DraftProposal(data, []string{"rotor"}, ticket.Human, id(t, "00003/P3"))
	if err != nil {
		t.Fatal(err)
	}
	if f3.Serial != 6 || f3.Slug != "more" || f3.Status != ticket.Draft || f3.Origin != "00003/P3" || len(f3.BlockedBy) != 0 ||
		f3.Playbook().Kind != job.KindFeature {
		t.Errorf("P3's job = %+v", f3)
	}
	if body := string(f3.Body); !strings.Contains(body, "# more-00006 - More") || !strings.Contains(body, "Body.") ||
		!strings.Contains(body, "00003/P1 (Split the parser, not triaged yet)") || !strings.Contains(body, "00003/P2 (Fix the crash, not triaged yet)") {
		t.Errorf("P3's body:\n%s", body)
	}

	f1, err := action.DraftProposal(data, []string{"rotor"}, ticket.Human, id(t, "00003/P1"))
	if err != nil {
		t.Fatal(err)
	}
	if f1.Playbook().Kind != job.KindChore || !slices.Equal(f1.SpecTouches, []string{"internal/parse/**"}) || f1.Origin != "00003/P1" {
		t.Errorf("P1's job = %+v", f1)
	}
	f2, err := action.DraftProposal(data, []string{"rotor"}, ticket.Human, id(t, "00003/P2"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f2.BlockedBy, []int{f1.Serial}) || f2.Playbook().Kind != job.KindBug || strings.Contains(string(f2.Body), "It comes after") {
		t.Errorf("P2's job: blocked_by %v, kind %s\n%s", f2.BlockedBy, f2.Playbook().Kind, f2.Body)
	}
	if len(job.MissingSections(f2)) != 0 {
		t.Errorf("P2's bug lacks %v", job.MissingSections(f2))
	}
	ps, _ := action.ListProposals(data, 3, true)
	for _, p := range ps[0].Proposals {
		if p.Status != proposal.Closed || !strings.HasPrefix(p.Outcome, action.DraftedPrefix) || len(p.Jobs) != 1 {
			t.Errorf("%s: %s %q %v", p.ID, p.Status, p.Outcome, p.Jobs)
		}
	}
	if _, err := action.DraftProposal(data, nil, ticket.Human, id(t, "00003/P1")); err == nil || !strings.Contains(err.Error(), "is closed") {
		t.Errorf("draft twice: %v", err)
	}
	if _, err := os.Stat(f2.Path); err != nil {
		t.Error(err)
	}
}
