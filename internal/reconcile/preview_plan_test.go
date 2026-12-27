package reconcile

import (
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ship/preview"
	"github.com/Charg/rotor/internal/ticket"
)

func previewActs(d Decision) []string {
	var out []string
	for _, a := range d.Actions {
		switch {
		case a.Kind.previewKind():
			out = append(out, string(a.Kind)+" "+a.ID.String()+" "+a.SHA)
		case a.Repo != "":
			out = append(out, string(a.Kind)+" "+a.Repo+" "+a.SHA)
		}
	}
	return out
}

func TestPlanPreviews(t *testing.T) {
	j7, j8 := ticket.JobID(7), ticket.JobID(8)
	merging := func(id ticket.ID, head string, rec preview.Record) ship.PreviewFacts {
		return ship.PreviewFacts{ID: id, Repo: "app", Merging: true, Head: head, Record: rec}
	}
	attempt := func(sha string, o preview.Outcome, started time.Time) preview.Record {
		return preview.Record{Attempt: &preview.Attempt{SHA: sha, Outcome: o, Started: started}}
	}
	for _, tc := range []struct {
		name     string
		previews []ship.PreviewFacts
		ships    []ship.Facts
		lane     bool
		terms    []hc.Terminal
		state    func(*State)
		want     []string
	}{
		{name: "entered merging", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})}, want: []string{"preview 00007 h"}},
		{name: "lane busy", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})}, lane: true},
		{name: "built at head", previews: []ship.PreviewFacts{merging(j7, "h", attempt("h", preview.Built, now))}},
		{name: "new head", previews: []ship.PreviewFacts{merging(j7, "h2", attempt("h1", preview.Built, now))}, want: []string{"preview 00007 h2"}},
		{name: "not merging", previews: []ship.PreviewFacts{{ID: j7, Repo: "app", Head: "h"}}},
		{name: "facts unreadable", previews: []ship.PreviewFacts{{ID: j7, Repo: "app", Merging: true, Head: "h", Err: "boom"}}},
		{name: "ship goes before a preview", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})},
			ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "old"}}}, want: []string{"ship app new"}},
		{name: "a ship delivery goes before a preview too", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})},
			ships: []ship.Facts{{Repo: "app", Head: "old", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old"}}}}, want: []string{"deliver app old"}},
		{name: "a ship build under way holds previews", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})},
			ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now}}}}},
		{name: "one build at a time", previews: []ship.PreviewFacts{merging(j7, "h7", preview.Record{}), merging(j8, "h8", preview.Record{})},
			want: []string{"preview 00007 h7"}},
		{name: "a skip needs no lane", lane: true, previews: []ship.PreviewFacts{{ID: j7, Repo: "app", Merging: true, Head: "h",
			When: []string{"app/**"}, Changed: []string{"docs/x.md"}}}, want: []string{"preview-skip 00007 h"}},
		{name: "a restart while it builds starts nothing", previews: []ship.PreviewFacts{merging(j7, "h", attempt("h", preview.Building, now.Add(-time.Second)))}},
		{name: "building, terminal live", terms: []hc.Terminal{previewer("00007", hc.StateLive)},
			previews: []ship.PreviewFacts{merging(j7, "h", attempt("h", preview.Building, now.Add(-time.Hour)))}},
		{name: "a starting build holds the lane for other jobs", previews: []ship.PreviewFacts{
			merging(j7, "h7", attempt("h7", preview.Building, now)), merging(j8, "h8", preview.Record{})}},
		{name: "build lost", terms: []hc.Terminal{previewer("00007", hc.StateFinished)},
			previews: []ship.PreviewFacts{merging(j7, "h", attempt("h", preview.Building, now.Add(-ship.StartingFor)))}, want: []string{"preview-lost 00007 h"}},
		{name: "a lost build is found after the job moved on",
			previews: []ship.PreviewFacts{{ID: j7, Repo: "app", Record: attempt("h", preview.Building, now.Add(-time.Hour))}}, want: []string{"preview-lost 00007 h"}},
		{name: "delivery due", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built},
			Built: "h", Delivery: &preview.Delivery{SHA: "h"}})}, want: []string{"preview-deliver 00007 h"}},
		{name: "delivery not yet due", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{Attempt: &preview.Attempt{SHA: "h", Outcome: preview.Built},
			Built: "h", Delivery: &preview.Delivery{SHA: "h", Attempts: 1, Next: now.Add(time.Minute)}})}},
		{name: "a new head builds before the old one's delivery", previews: []ship.PreviewFacts{merging(j7, "h2", preview.Record{
			Attempt: &preview.Attempt{SHA: "h1", Outcome: preview.Built}, Built: "h1", Delivery: &preview.Delivery{SHA: "h1"}})}, want: []string{"preview 00007 h2"}},
		{name: "backed off", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})},
			state: func(s *State) { s.ShipBackoff = map[string]time.Time{previewBackoffKey(j7): now.Add(time.Minute)} }},
		{name: "paused still previews", previews: []ship.PreviewFacts{merging(j7, "h", preview.Record{})},
			state: func(s *State) { s.Paused = true }, want: []string{"preview 00007 h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := State{Config: cfg(1), Now: now, Ships: tc.ships, Previews: tc.previews, ShipLane: tc.lane, Terminals: tc.terms}
			if tc.state != nil {
				tc.state(&s)
			}
			if got := previewActs(Decide(s)); !slices.Equal(got, tc.want) {
				t.Fatalf("actions = %q, want %q", got, tc.want)
			}
		})
	}
}

func previewer(id, state string) hc.Terminal {
	return hc.Terminal{Address: "t-preview", State: state, Labels: map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RolePreviewer, hc.LabelPreview: id}}
}

func TestPreviewActionsStartNoAgent(t *testing.T) {
	for _, k := range []Kind{Preview, PreviewDeliver, PreviewSkip, PreviewLost} {
		if k.mayStartAgent() || !k.previewKind() {
			t.Errorf("%s may start an agent, or isn't a preview action", k)
		}
	}
}
