package job_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestPlaybookFor(t *testing.T) {
	def, ok := job.PlaybookFor("")
	if !ok || def.Kind != job.KindFeature || !def.Dispatched || len(def.Rules) == 0 {
		t.Errorf(`PlaybookFor("") = %+v, %v`, def, ok)
	}
	named, ok := job.PlaybookFor("feature")
	if !ok || !reflect.DeepEqual(named, def) {
		t.Errorf(`PlaybookFor("feature") = %+v, %v; want %+v`, named, ok, def)
	}
	inbox, ok := job.PlaybookFor("inbox")
	if !ok || inbox.Kind != job.KindInbox || inbox.Dispatched || len(inbox.Rules) != 0 {
		t.Errorf(`PlaybookFor("inbox") = %+v, %v`, inbox, ok)
	}
	if job.RulesFor("inbox") != nil {
		t.Error("the inbox has rules")
	}
	if p, ok := job.PlaybookFor("other"); ok {
		t.Errorf(`PlaybookFor("other") = %+v, true`, p)
	}
	if !reflect.DeepEqual(job.Kinds, []string{"feature", "bug", "chore", "spike", "inbox"}) {
		t.Errorf("Kinds = %v", job.Kinds)
	}
}

func TestPlaybookForBug(t *testing.T) {
	bug, ok := job.PlaybookFor("bug")
	if !ok || bug.Kind != job.KindBug || !bug.Dispatched || bug.DefaultType != "fix" ||
		bug.Tickets != job.TicketsOptional || !reflect.DeepEqual(bug.SpecSections, []string{"Reproduction"}) {
		t.Errorf(`PlaybookFor("bug") = %+v, %v`, bug, ok)
	}
	def, _ := job.PlaybookFor("")
	if !reflect.DeepEqual(bug.Rules, def.Rules) {
		t.Error("a bug doesn't follow the feature state machine")
	}
	if def.DefaultType != "feat" || def.Tickets != job.TicketsRequired || len(def.SpecSections) != 0 {
		t.Errorf("feature playbook = %+v", def)
	}
}

func TestPlaybookForChore(t *testing.T) {
	chore, ok := job.PlaybookFor("chore")
	if !ok || chore.Kind != job.KindChore || !chore.Dispatched || chore.DefaultType != "chore" ||
		chore.Tickets != job.TicketsOptional || len(chore.SpecSections) != 0 ||
		chore.Grading != job.GradeVerify || chore.PromptOverride {
		t.Errorf(`PlaybookFor("chore") = %+v, %v`, chore, ok)
	}
	def, _ := job.PlaybookFor("")
	if !reflect.DeepEqual(chore.Rules, def.Rules) {
		t.Error("a chore doesn't follow the feature state machine")
	}
}

func TestPlaybookForSpike(t *testing.T) {
	spike, ok := job.PlaybookFor("spike")
	if !ok || spike.Kind != job.KindSpike || !spike.Dispatched || spike.DefaultType != "" ||
		spike.Tickets != job.TicketsNone || !reflect.DeepEqual(spike.SpecSections, []string{"Questions"}) ||
		spike.Grading != job.GradeWholeUnit || spike.Deliverable != job.DeliverReport || spike.PromptOverride {
		t.Errorf(`PlaybookFor("spike") = %+v, %v`, spike, ok)
	}
	for _, review := range []bool{true, false} {
		if got := spike.Satisfied(review); got != ticket.Done {
			t.Errorf("spike Satisfied(%v) = %s, want done", review, got)
		}
	}
	for _, kind := range []string{"feature", "bug", "chore"} {
		p, _ := job.PlaybookFor(kind)
		if p.Deliverable != job.DeliverPR || p.Satisfied(true) != ticket.Review || p.Satisfied(false) != ticket.Merging {
			t.Errorf("%s: Deliverable = %v, Satisfied = %s, %s", kind, p.Deliverable, p.Satisfied(true), p.Satisfied(false))
		}
	}
}

// TestPlaybookReviewed: features, bugs and chores go through code review; spikes and the inbox
// never do.
func TestPlaybookReviewed(t *testing.T) {
	for kind, want := range map[string]bool{
		"": true, job.KindFeature: true, job.KindBug: true, job.KindChore: true, job.KindSpike: false, job.KindInbox: false,
	} {
		if p, _ := job.PlaybookFor(kind); p.Reviewed != want {
			t.Errorf("%q: Reviewed = %v, want %v", kind, p.Reviewed, want)
		}
	}
}

// TestCheckSpike: a spike follows the feature state machine without review or failed → done (it has
// no PR), and goes from grading to done for rotor.
func TestCheckSpike(t *testing.T) {
	actors := []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor}
	for _, from := range ticket.Statuses {
		for _, to := range ticket.Statuses {
			for _, actor := range actors {
				want := false
				if from != ticket.Merging && to != ticket.Merging && from != ticket.Review && to != ticket.Review {
					for _, a := range featureMoves[[2]ticket.Status{from, to}] {
						want = want || a == actor
					}
				}
				if to == ticket.Done {
					want = from == ticket.Grading && actor == ticket.Rotor
				}
				if got := job.Check("spike", from, to, actor) == nil; got != want {
					t.Errorf("spike: %s → %s by %s: allowed=%v, want %v", from, to, actor, got, want)
				}
			}
		}
	}
	// The job table is unchanged: a job still can't skip review.
	if job.Check("feature", ticket.Grading, ticket.Done, ticket.Rotor) == nil {
		t.Error("feature grading → done allowed")
	}
}

func TestMissingSections(t *testing.T) {
	for _, tc := range []struct {
		name, kind, body string
		want             []string
	}{
		{"feature needs none", "", "# T\n", nil},
		{"bug without", "bug", "# T\n\n## Problem\n\nReproduction steps below.\n", []string{"Reproduction"}},
		{"chore needs none", "chore", "# T\n", nil},
		{"bug with", "bug", "# T\n\n## Reproduction\n\n1. Run it.\n", nil},
		{"spike without", "spike", "# T\n\n## Problem\n", []string{"Questions"}},
		{"spike with", "spike", "# T\n\n## Questions\n\n1. Can we?\n", nil},
		{"deeper heading doesn't count", "bug", "# T\n\n### Reproduction\n", []string{"Reproduction"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: draft\nkind: "+tc.kind+"\n---\n"+tc.body), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := job.MissingSections(f); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("MissingSections = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseKind(t *testing.T) {
	for kind, want := range map[string]string{"": "feature", "feature": "feature", "inbox": "inbox"} {
		data := "---\nstatus: draft\n"
		if kind != "" {
			data += "kind: " + kind + "\n"
		}
		f, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte(data+"---\n"+body), nil)
		if err != nil {
			t.Fatalf("kind %q: %v", kind, err)
		}
		if f.Kind != kind || f.Playbook().Kind != want {
			t.Errorf("kind %q: Kind=%q playbook=%q", kind, f.Kind, f.Playbook().Kind)
		}
	}
	_, err := job.Parse(7, "demo", "/d", "/d/spec.md", []byte("---\nstatus: draft\nkind: other\n---\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "feature") || !strings.Contains(err.Error(), "inbox") {
		t.Errorf("unknown kind: err = %v", err)
	}
}

// featureMoves is the feature state machine before playbooks: Check for a feature must accept
// exactly these moves.
var featureMoves = map[[2]ticket.Status][]ticket.Actor{
	{ticket.Draft, ticket.Ready}:           {ticket.Human, ticket.Director},
	{ticket.Ready, ticket.Draft}:           {ticket.Human, ticket.Director},
	{ticket.Ready, ticket.InProgress}:      {ticket.Rotor},
	{ticket.InProgress, ticket.NeedsInput}: {ticket.Worker},
	{ticket.NeedsInput, ticket.InProgress}: {ticket.Human},
	{ticket.InProgress, ticket.Grading}:    {ticket.Worker},
	{ticket.Grading, ticket.InProgress}:    {ticket.Rotor},
	{ticket.Grading, ticket.Merging}:       {ticket.Rotor},
	{ticket.Grading, ticket.Review}:        {ticket.Rotor},
	{ticket.Review, ticket.Merging}:        {ticket.Human, ticket.Rotor},
	{ticket.Review, ticket.InProgress}:     {ticket.Rotor},
	{ticket.Review, ticket.Failed}:         {ticket.Human, ticket.Rotor},
	{ticket.Merging, ticket.Done}:          {ticket.Rotor},
	{ticket.Merging, ticket.InProgress}:    {ticket.Rotor},
	{ticket.Ready, ticket.Failed}:          {ticket.Human, ticket.Rotor},
	{ticket.InProgress, ticket.Failed}:     {ticket.Human, ticket.Rotor},
	{ticket.NeedsInput, ticket.Failed}:     {ticket.Human, ticket.Rotor},
	{ticket.Grading, ticket.Failed}:        {ticket.Human, ticket.Rotor},
	{ticket.Merging, ticket.Failed}:        {ticket.Human, ticket.Rotor},
	{ticket.Failed, ticket.Ready}:          {ticket.Human, ticket.Rotor, ticket.Director},
	{ticket.Failed, ticket.Draft}:          {ticket.Human, ticket.Director},
	{ticket.Failed, ticket.Merging}:        {ticket.Human},
	{ticket.Failed, ticket.Done}:           {ticket.Rotor},
	{ticket.Failed, ticket.Superseded}:     {ticket.Human, ticket.Director},
}

func TestCheckByKind(t *testing.T) {
	actors := []ticket.Actor{ticket.Human, ticket.Worker, ticket.Rotor, ticket.Director}
	for _, kind := range []string{"", "feature"} {
		for _, from := range ticket.Statuses {
			for _, to := range ticket.Statuses {
				for _, actor := range actors {
					want := false
					for _, a := range featureMoves[[2]ticket.Status{from, to}] {
						want = want || a == actor
					}
					if got := job.Check(kind, from, to, actor) == nil; got != want {
						t.Errorf("kind %q: %s → %s by %s: allowed=%v, want %v", kind, from, to, actor, got, want)
					}
				}
			}
		}
	}
	err := job.Check("inbox", ticket.Draft, ticket.Ready, ticket.Human)
	if err == nil || !strings.Contains(err.Error(), "concern inbox") {
		t.Errorf("inbox draft → ready: err = %v", err)
	}
	if job.Check("other", ticket.Draft, ticket.Ready, ticket.Human) == nil {
		t.Error("unknown kind draft → ready allowed")
	}
}

// Only rotor moves a failed job to done (its PR was merged outside rotor), and only a kind that
// delivers a PR.
func TestCheckFailedDone(t *testing.T) {
	for kind, want := range map[string]bool{"": true, "feature": true, "bug": true, "chore": true, "spike": false, "inbox": false} {
		if got := job.Check(kind, ticket.Failed, ticket.Done, ticket.Rotor) == nil; got != want {
			t.Errorf("kind %q: rotor failed → done allowed=%v, want %v", kind, got, want)
		}
		for _, a := range []ticket.Actor{ticket.Human, ticket.Worker, ticket.Director} {
			if job.Check(kind, ticket.Failed, ticket.Done, a) == nil {
				t.Errorf("kind %q: %s failed → done allowed", kind, a)
			}
		}
	}
}

// Only a person or a director parks a ready or failed job back to draft, whatever its kind; the
// inbox never moves.
func TestCheckPark(t *testing.T) {
	for _, from := range []ticket.Status{ticket.Ready, ticket.Failed} {
		for _, kind := range []string{"", "feature", "bug", "chore", "spike"} {
			for _, a := range []ticket.Actor{ticket.Human, ticket.Director} {
				if err := job.Check(kind, from, ticket.Draft, a); err != nil {
					t.Errorf("kind %q: %s %s → draft: %v", kind, a, from, err)
				}
			}
			for _, a := range []ticket.Actor{ticket.Worker, ticket.Rotor} {
				if job.Check(kind, from, ticket.Draft, a) == nil {
					t.Errorf("kind %q: %s %s → draft allowed", kind, a, from)
				}
			}
		}
		if err := job.Check("inbox", from, ticket.Draft, ticket.Human); !errors.Is(err, job.ErrNeverMoves) {
			t.Errorf("inbox %s → draft: %v", from, err)
		}
	}
}

func TestDispatched(t *testing.T) {
	evs := []events.Event{
		{Ticket: "00004", From: "draft", To: "ready"},
		{Ticket: "00005", From: "ready", To: "in-progress"},
		{Ticket: "00004/01", From: "ready", To: "in-progress"},
	}
	if job.Dispatched(evs, 4) {
		t.Error("00004 dispatched")
	}
	if !job.Dispatched(evs, 5) {
		t.Error("00005 not dispatched")
	}
}

func TestTransitionInboxRefused(t *testing.T) {
	r := t.TempDir()
	spec := "---\nstatus: draft\nkind: inbox\n---\n\n# Concern inbox\n"
	testutil.WriteFile(t, r, "jobs/inbox-00001/spec.md", spec)
	_, _, err := job.Transition(r, job.Request{Serial: 1, To: ticket.Ready, Actor: ticket.Human})
	if err == nil || !strings.Contains(err.Error(), "concern inbox") {
		t.Fatalf("err = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(r, "jobs/inbox-00001/spec.md"))
	if err != nil || string(data) != spec {
		t.Errorf("spec changed: %q, %v", data, err)
	}
	evs, err := events.Read(r)
	if err != nil || len(evs) != 0 {
		t.Errorf("events = %v, %v", evs, err)
	}
}

func TestIsInbox(t *testing.T) {
	for kind, want := range map[string]bool{"": false, "feature": false, "inbox": true} {
		if got := job.IsInbox(&job.Job{Kind: kind}); got != want {
			t.Errorf("IsInbox(kind %q) = %v", kind, got)
		}
	}
}
