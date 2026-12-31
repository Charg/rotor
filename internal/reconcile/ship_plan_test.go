package reconcile

import (
	"slices"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/limit"
	"github.com/Charg/rotor/internal/ship"
)

func shipActs(d Decision) []string {
	var out []string
	for _, a := range d.Actions {
		if a.Repo != "" {
			out = append(out, string(a.Kind)+" "+a.Repo+" "+a.SHA)
		}
	}
	return out
}

func TestPlanShips(t *testing.T) {
	built := ship.Record{Shipped: "old", Builds: []ship.Kept{{SHA: "old"}}}
	for _, tc := range []struct {
		name  string
		ships []ship.Facts
		lane  bool
		terms []hc.Terminal
		state func(*State)
		want  []string
	}{
		{name: "ahead, lane free", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built}}, want: []string{"ship app new"}},
		{name: "no record yet", ships: []ship.Facts{{Repo: "app", Head: "new"}}, want: []string{"ship app new"}},
		{name: "lane busy", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built}}, lane: true},
		{name: "up to date", ships: []ship.Facts{{Repo: "app", Head: "old", Record: built}}},
		{name: "facts unreadable", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built, Err: "boom"}}},
		{name: "failed at head", ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Failed}}}}},
		{name: "requested after a failure", ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Failed}, Request: &ship.Request{}}}},
			want: []string{"ship app new"}},
		{name: "one build at a time", ships: []ship.Facts{{Repo: "api", Head: "a2", Record: ship.Record{Shipped: "a1"}}, {Repo: "web", Head: "w2", Record: ship.Record{Shipped: "w1"}}},
			want: []string{"ship api a2"}},
		{name: "a skip needs no lane", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built, When: []string{"app/**"}, Changed: []string{"docs/x"}}}, lane: true,
			want: []string{"ship-skip app new"}},
		{name: "delivery due", ships: []ship.Facts{{Repo: "app", Head: "old", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old"}}}},
			want: []string{"deliver app old"}},
		{name: "delivery retry due", ships: []ship.Facts{{Repo: "app", Head: "old", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old", Attempts: 2, Next: now}}}},
			want: []string{"deliver app old"}},
		{name: "delivery not yet due", ships: []ship.Facts{{Repo: "app", Head: "old", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old", Attempts: 1, Next: now.Add(time.Minute)}}}}},
		{name: "delivery waits for the lane", ships: []ship.Facts{{Repo: "app", Head: "old", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old"}}}}, lane: true},
		{name: "a pinned build's delivery goes before the branch builds", ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "older", Requested: true}}}},
			want: []string{"deliver app older"}},
		{name: "a pinned build's retry waits for the branch build", ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "older", Requested: true, Attempts: 1}}}},
			want: []string{"ship app new"}},
		{name: "an unpinned delivery of another commit waits for the branch build", ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "skipped", Delivery: &ship.Delivery{SHA: "older"}}}},
			want: []string{"ship app new"}},
		{name: "a build goes before a delivery", ships: []ship.Facts{{Repo: "app", Head: "new", Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old"}}}},
			want: []string{"ship app new"}},
		{name: "building, lane held", lane: true, ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now.Add(-time.Hour)}}}}},
		{name: "building, terminal live", terms: []hc.Terminal{shipper("app", hc.StateLive)}, ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now.Add(-time.Hour)}}}}},
		{name: "building, just started", ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now.Add(-time.Second)}}}}},
		{name: "a starting build holds the lane for other repos", ships: []ship.Facts{
			{Repo: "api", Head: "a2", Record: ship.Record{Shipped: "a1", Attempt: &ship.Attempt{SHA: "a2", Outcome: ship.Building, Started: now}}},
			{Repo: "web", Head: "w2", Record: ship.Record{Shipped: "w1"}}}},
		{name: "build lost", terms: []hc.Terminal{shipper("app", hc.StateFinished)}, ships: []ship.Facts{{Repo: "app", Head: "new",
			Record: ship.Record{Shipped: "old", Attempt: &ship.Attempt{SHA: "new", Outcome: ship.Building, Started: now.Add(-ship.StartingFor)}}}},
			want: []string{"ship-lost app new"}},
		{name: "delivery lost", ships: []ship.Facts{{Repo: "app", Head: "old",
			Record: ship.Record{Shipped: "old", Delivery: &ship.Delivery{SHA: "old", Started: now.Add(-time.Hour)}}}},
			want: []string{"ship-lost app old"}},
		{name: "backed off", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built}},
			state: func(s *State) { s.ShipBackoff = map[string]time.Time{"app": now.Add(time.Minute)} }},
		{name: "paused still ships", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built}},
			state: func(s *State) { s.Paused = true }, want: []string{"ship app new"}},
		{name: "the account hold doesn't hold it", ships: []ship.Facts{{Repo: "app", Head: "new", Record: built}},
			state: func(s *State) { s.Limit = limit.State{Kind: cost.RefusalLimit, Lifts: now.Add(time.Hour)} }, want: []string{"ship app new"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := State{Config: cfg(1), Now: now, Ships: tc.ships, ShipLane: tc.lane, Terminals: tc.terms}
			if tc.state != nil {
				tc.state(&s)
			}
			if got := shipActs(Decide(s)); !slices.Equal(got, tc.want) {
				t.Fatalf("ship actions = %q, want %q", got, tc.want)
			}
		})
	}
}

func shipper(repo, state string) hc.Terminal {
	return hc.Terminal{Address: "t-ship", State: state, Labels: map[string]string{hc.LabelProject: "proj", hc.LabelRole: hc.RoleShipper, hc.LabelRepo: repo}}
}

func TestShipActionsStartNoAgent(t *testing.T) {
	for _, k := range []Kind{Ship, Deliver, ShipSkip, ShipLost} {
		if k.mayStartAgent() {
			t.Errorf("%s may start an agent", k)
		}
	}
}
