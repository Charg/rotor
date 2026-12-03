package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

// ftk is ticket <serial>/<n> in status with optional extra frontmatter lines.
func ftk(t *testing.T, serial, n int, status ticket.Status, extra ...string) *ticket.Ticket {
	t.Helper()
	data := fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n%s\n---\nbody\n", n, status, strings.Join(extra, "\n"))
	path := fmt.Sprintf("/repo/.scratch/f-%05d/issues/%02d-t%d.md", serial, n, n)
	tt, err := ticket.Parse(ticket.ID{Feature: serial, Number: n}, "f", fmt.Sprintf("t%d", n), path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

// ft is feature <serial> with spec frontmatter (no frontmatter at all when status is "") and its
// tickets.
func ft(t *testing.T, serial int, status ticket.Status, frontmatter string, tickets ...*ticket.Ticket) *feature.Feature {
	t.Helper()
	data := "# F\n"
	if status != "" {
		data = fmt.Sprintf("---\nstatus: %s\n%s\n---\n# F\n", status, frontmatter)
	}
	f, err := feature.Parse(serial, "f", "/repo/.scratch/f", "/repo/.scratch/f/spec.md", []byte(data), tickets)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// fstate is a State with features fs, their tickets and loose (legacy) tickets.
func fstate(maxWorkers int, fs []*feature.Feature, loose ...*ticket.Ticket) State {
	s := State{Config: cfg(maxWorkers), Features: fs, Now: now}
	for _, f := range fs {
		s.Tickets = append(s.Tickets, f.Tickets...)
	}
	s.Tickets = append(s.Tickets, loose...)
	slices.SortFunc(s.Tickets, func(a, b *ticket.Ticket) int {
		if a.ID.Less(b.ID) {
			return -1
		}
		return 1
	})
	return s
}

// alive adds a live, unlabelled terminal at each of addrs, the recorded workers' addresses.
func alive(s State, addrs ...string) State {
	for _, a := range addrs {
		s.Terminals = append(s.Terminals, hc.Terminal{Address: a, State: hc.StateLive})
	}
	return s
}

// featureWorker is a terminal labelled as feature serial's worker.
func featureWorker(addr string, serial int, live bool) hc.Terminal {
	term := hc.Terminal{Address: addr, State: hc.StateLive, Labels: map[string]string{
		"rotor.project": "proj", "rotor.role": "worker", "rotor.feature": feature.FormatSerial(serial),
	}}
	if !live {
		code := 1
		term.State, term.ExitCode, term.Reason = hc.StateFinished, &code, "exited"
	}
	return term
}

func TestPlanFeatures(t *testing.T) {
	ready := func(t *testing.T, serial int, frontmatter string, touches string) *feature.Feature {
		return ft(t, serial, ticket.Ready, frontmatter,
			ftk(t, serial, 1, ticket.Done, "touches: ["+touches+"]"),
			ftk(t, serial, 2, ticket.Ready, `blocked_by: ["01"]`),
		)
	}
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  []string // "kind <id>"
		wait  []string // "<id> reason substring"
	}{
		{
			name: "a ready feature dispatches as a whole; its tickets don't dispatch one by one",
			state: func(t *testing.T) State {
				return fstate(3, []*feature.Feature{ready(t, 1, "", "")})
			},
			want: []string{"dispatch 00001"},
		},
		{
			name: "the inbox and draft, in-progress or done features are not dispatched",
			state: func(t *testing.T) State {
				return fstate(3, []*feature.Feature{
					ft(t, 1, ticket.Ready, "kind: inbox", ftk(t, 1, 1, ticket.Draft)),
					ft(t, 2, ticket.Draft, ""),
					ft(t, 3, ticket.Done, ""),
				})
			},
		},
		{
			name: "a ready concern in a draft inbox is never dispatched on its own",
			state: func(t *testing.T) State {
				return fstate(3, []*feature.Feature{
					ft(t, 1, ticket.Draft, "kind: inbox", ftk(t, 1, 1, ticket.Ready)),
				})
			},
		},
		{
			name: "blocked features wait until every blocking feature is done",
			state: func(t *testing.T) State {
				return fstate(5, []*feature.Feature{
					ft(t, 1, ticket.Done, ""),
					ft(t, 2, ticket.Review, `worker: "w2"`),
					ready(t, 3, `blocked_by: ["00001"]`, ""),
					ready(t, 4, `blocked_by: ["00001", "00002"]`, ""),
					ready(t, 5, `blocked_by: ["00009"]`, ""), // missing
				})
			},
			want: []string{"dispatch 00003"},
		},
		{
			name: "a feature whose tickets' touches overlap an active feature or ticket waits",
			state: func(t *testing.T) State {
				return alive(fstate(5, []*feature.Feature{
					ft(t, 1, ticket.InProgress, `worker: "w1"`, ftk(t, 1, 1, ticket.Ready, `touches: ["a/**"]`)),
					ready(t, 2, "", `"b", "a/x.go"`),
					ready(t, 3, "", `"c/**"`),
					ready(t, 5, "", `"d/x.go"`),
				}, ftk(t, 4, 1, ticket.InProgress, `worker: "w4"`, `touches: ["c/y.go"]`)), "w1", "w4")
			},
			want: []string{"dispatch 00005"},
			wait: []string{"00002 touches overlap 00001", "00003 touches overlap 00004/01"},
		},
		{
			name: "a ticket dispatched one by one waits for an overlapping active feature",
			state: func(t *testing.T) State {
				return fstate(5, []*feature.Feature{
					ft(t, 1, ticket.Grading, `worker: "w1"`, ftk(t, 1, 1, ticket.Done, `touches: ["a/**"]`)),
				}, ftk(t, 2, 1, ticket.Ready, `touches: ["a/b"]`))
			},
			wait: []string{"00002/01 touches overlap 00001"},
		},
		{
			name: "max_workers counts features and tickets together",
			state: func(t *testing.T) State {
				return alive(fstate(2, []*feature.Feature{
					ft(t, 2, ticket.NeedsInput, `worker: "w2"`),
					ready(t, 3, "", ""),
				}, ftk(t, 1, 1, ticket.InProgress, `worker: "w1"`), ftk(t, 4, 1, ticket.Ready)), "w1")
			},
			wait: []string{"00003 max_workers (2) reached", "00004/01 max_workers (2) reached"},
		},
		{
			name: "oldest first across features and tickets, and each dispatch takes a slot",
			state: func(t *testing.T) State {
				return fstate(2, []*feature.Feature{ready(t, 3, "", ""), ready(t, 2, "", "")},
					ftk(t, 1, 1, ticket.Ready), ftk(t, 4, 1, ticket.Ready))
			},
			want: []string{"dispatch 00001/01", "dispatch 00002"},
			wait: []string{"00003 max_workers", "00004/01 max_workers"},
		},
		{
			name: "restart mid-dispatch: a ready feature whose worker already started waits, no second worker",
			state: func(t *testing.T) State {
				s := fstate(3, []*feature.Feature{ready(t, 1, "", ""), ready(t, 2, "", "")})
				s.Terminals = []hc.Terminal{featureWorker("w1", 1, true)}
				s.Worktrees = []string{"/repo-wt/00002"}
				return s
			},
			wait: []string{"00001 left over from an earlier worker: terminal w1", "00002 left over from an earlier worker: worktree"},
		},
		{
			name: "an in-progress feature with a live worker: nothing to do",
			state: func(t *testing.T) State {
				s := fstate(3, []*feature.Feature{ft(t, 1, ticket.InProgress, `worker: "w1"`)})
				s.Terminals = []hc.Terminal{featureWorker("w1", 1, true)}
				return s
			},
		},
		{
			name: "a dead feature worker is redispatched once, then the feature fails",
			state: func(t *testing.T) State {
				s := fstate(3, []*feature.Feature{
					ft(t, 1, ticket.InProgress, `worker: "w1"`),
					ft(t, 2, ticket.InProgress, `worker: "w2"`),
					ft(t, 3, ticket.InProgress, ""),
				})
				s.Terminals = []hc.Terminal{featureWorker("w1", 1, false)}
				s.Redispatches = map[ticket.ID]int{ticket.FeatureID(2): 1}
				return s
			},
			want: []string{"redispatch 00001", "fail 00002", "redispatch 00003"},
		},
		{
			name: "legacy per-ticket dispatch for tickets of a feature that is not readied",
			state: func(t *testing.T) State {
				return fstate(5, []*feature.Feature{
					ft(t, 1, ticket.Draft, "", ftk(t, 1, 1, ticket.Ready), ftk(t, 1, 2, ticket.Draft)),
					ft(t, 2, "", "", ftk(t, 2, 1, ticket.Done), ftk(t, 2, 2, ticket.Ready, `blocked_by: ["01"]`)),
					ft(t, 3, ticket.Failed, "", ftk(t, 3, 1, ticket.Ready)), // failed feature: its tickets wait for it
				})
			},
			want: []string{"dispatch 00001/01", "dispatch 00002/02"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.state(t)
			s.Config.WorktreeRoot = "/repo-wt"
			d := Decide(s)
			got := []string{}
			for _, a := range d.Actions {
				got = append(got, fmt.Sprintf("%s %s", a.Kind, a.ID))
			}
			if want := append([]string{}, tt.want...); !slices.Equal(got, want) {
				t.Errorf("actions = %q, want %q", got, want)
			}
			var waits []string
			for _, w := range d.Waiting {
				waits = append(waits, w.String())
			}
			for _, w := range tt.wait {
				if !slices.ContainsFunc(waits, func(got string) bool { return strings.Contains(got, w) }) {
					t.Errorf("waiting = %q, want one containing %q", waits, w)
				}
			}
			if len(waits) != len(tt.wait) {
				t.Errorf("waiting = %q, want %d", waits, len(tt.wait))
			}
		})
	}
}

func TestRedispatchesCountsFeatures(t *testing.T) {
	ev := func(id, from, to, detail string) events.Event {
		return events.Event{Ticket: id, From: from, To: to, Actor: "rotor", Detail: detail}
	}
	got := Redispatches([]events.Event{
		ev("00003", "ready", "in-progress", "worker w1"),
		ev("00003", "in-progress", "in-progress", "redispatch: worker w1 is gone; worker w2"),
		ev("00004", "ready", "in-progress", "worker w3"),
		ev("00004", "in-progress", "in-progress", "redispatch: x; worker w4"),
		ev("00004", "in-progress", "failed", "died"),
		ev("00004", "ready", "in-progress", "worker w5"),
	})
	if len(got) != 1 || got[ticket.FeatureID(3)] != 1 {
		t.Errorf("Redispatches = %v, want only 00003: 1", got)
	}
}

// featureGrader is a terminal labelled as the grader of ticket n of feature serial.
func featureGrader(addr string, serial, n int, phase string) hc.Terminal {
	term := hc.Terminal{Address: addr, State: hc.StateLive, Labels: map[string]string{
		"rotor.project": "proj", "rotor.role": "grader", "rotor.feature": feature.FormatSerial(serial),
		"rotor.ticket": ticket.ID{Feature: serial, Number: n}.String(),
	}}
	switch phase {
	case "working":
		term.Status = &hc.Status{State: hc.StatusWorking}
	case "idle":
		term.Status = &hc.Status{State: hc.StatusIdle}
	case "exited":
		code := 0
		term.State, term.ExitCode, term.Reason = hc.StateFinished, &code, "exited"
	}
	return term
}

func TestPlanFeatureGradeReviewReap(t *testing.T) {
	grading := func(t *testing.T) *feature.Feature {
		return ft(t, 1, ticket.Grading, `worker: "w1"`,
			ftk(t, 1, 1, ticket.Done), ftk(t, 1, 2, ticket.Done), ftk(t, 1, 3, ticket.Done))
	}
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  []string
	}{
		{
			name: "a submitted feature with no graders yet: grade it",
			state: func(t *testing.T) State {
				return alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
			},
			want: []string{"grade 00001"},
		},
		{
			name: "every ticket's grader working: nothing to do",
			state: func(t *testing.T) State {
				s := alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
				s.Terminals = append(s.Terminals, featureGrader("g1", 1, 1, "working"),
					featureGrader("g2", 1, 2, "working"), featureGrader("g3", 1, 3, "working"))
				return s
			},
		},
		{
			name: "graders working or graded this round: nothing to do",
			state: func(t *testing.T) State {
				s := alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
				s.Terminals = append(s.Terminals, featureGrader("g2", 1, 2, "working"))
				s.Graded = map[ticket.ID]bool{{Feature: 1, Number: 1}: true, {Feature: 1, Number: 3}: true}
				return s
			},
		},
		{
			name: "one grader idle, the others working: collect its verdict",
			state: func(t *testing.T) State {
				s := alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
				s.Terminals = append(s.Terminals, featureGrader("g1", 1, 1, "idle"),
					featureGrader("g2", 1, 2, "working"), featureGrader("g3", 1, 3, "working"))
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a ticket with no grader and none graded (restart mid-start): start the missing one",
			state: func(t *testing.T) State {
				s := alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
				s.Terminals = append(s.Terminals, featureGrader("g1", 1, 1, "working"), featureGrader("g2", 1, 2, "working"))
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "every ticket graded (an earlier step stopped short of acting): grade it",
			state: func(t *testing.T) State {
				s := alive(fstate(3, []*feature.Feature{grading(t)}), "w1")
				s.Graded = map[ticket.ID]bool{{Feature: 1, Number: 1}: true, {Feature: 1, Number: 2}: true, {Feature: 1, Number: 3}: true}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a feature's graders are not a done ticket's leftovers, nor a dead worker's replacement",
			state: func(t *testing.T) State {
				s := fstate(3, []*feature.Feature{grading(t)})
				s.Terminals = []hc.Terminal{featureWorker("w1", 1, true), featureGrader("g1", 1, 1, "exited"),
					featureGrader("g2", 1, 2, "working"), featureGrader("g3", 1, 3, "working")}
				return s
			},
			want: []string{"grade 00001"},
		},
		{
			name: "a feature in review is watched",
			state: func(t *testing.T) State {
				return alive(fstate(3, []*feature.Feature{ft(t, 1, ticket.Review, `worker: "w1"`, ftk(t, 1, 1, ticket.Done))}), "w1")
			},
			want: []string{"watch-review 00001"},
		},
		{
			name: "a done feature with its worker or worktree left is reaped; a clean one is not",
			state: func(t *testing.T) State {
				s := fstate(3, []*feature.Feature{
					ft(t, 1, ticket.Done, `worker: "w1"`, ftk(t, 1, 1, ticket.Done)),
					ft(t, 2, ticket.Done, `worktree: "/repo-wt/00002"`, ftk(t, 2, 1, ticket.Done)),
					ft(t, 3, ticket.Done, "", ftk(t, 3, 1, ticket.Done)),
				})
				s.Terminals = []hc.Terminal{featureWorker("w1", 1, false)}
				s.Worktrees = []string{"/repo-wt/00002"}
				return s
			},
			want: []string{"reap 00001", "reap 00002"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.state(t)
			s.Config.WorktreeRoot = "/repo-wt"
			s.Grading, s.Reviewing = true, true
			got := []string{}
			for _, a := range Plan(s) {
				got = append(got, fmt.Sprintf("%s %s", a.Kind, a.ID))
			}
			if !slices.Equal(got, append([]string{}, tt.want...)) {
				t.Errorf("actions = %q, want %q", got, tt.want)
			}
		})
	}
}
