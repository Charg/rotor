package reconcile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ticket"
)

var now = time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

// tk is ticket 00001/<n> in status with optional extra frontmatter lines.
func tk(t *testing.T, n int, status ticket.Status, extra ...string) *ticket.Ticket {
	t.Helper()
	data := fmt.Sprintf("---\ntitle: T%d\nstatus: %s\n%s\n---\nbody\n", n, status, strings.Join(extra, "\n"))
	path := fmt.Sprintf("/repo/.scratch/f-00001/issues/%02d-t%d.md", n, n)
	tt, err := ticket.Parse(ticket.ID{Feature: 1, Number: n}, "f", fmt.Sprintf("t%d", n), path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tt
}

func id(n int) ticket.ID { return ticket.ID{Feature: 1, Number: n} }

func cfg(maxWorkers int) config.Config {
	c := config.Default("/repo")
	c.Project, c.MaxWorkers = "proj", maxWorkers
	return c
}

// worker is a terminal labelled as ticket n's worker.
func worker(addr string, n int, live bool) hc.Terminal {
	term := hc.Terminal{Address: addr, State: hc.StateLive, Labels: map[string]string{
		"rotor.project": "proj", "rotor.role": "worker", "rotor.ticket": id(n).String(),
	}}
	if !live {
		code := 1
		term.State, term.ExitCode, term.Reason = hc.StateFinished, &code, "exited"
	}
	return term
}

func grader(addr string, n int) hc.Terminal {
	term := worker(addr, n, true)
	term.Labels["rotor.role"] = "grader"
	return term
}

func acts(as ...string) []string { return as }

// render shows actions as "kind NN" for compact comparison.
func render(as []Action) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, fmt.Sprintf("%s %02d", a.Kind, a.ID.Number))
	}
	return out
}

func TestPlan(t *testing.T) {
	tests := []struct {
		name  string
		state func(t *testing.T) State
		want  []string
		// wait lists "NN substring" for tickets Decide must hold back.
		wait []string
	}{
		{
			name: "nothing to do",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Draft), tk(t, 2, ticket.Failed)}}
			},
			want: acts(),
		},
		{
			name: "core unavailable: no actions at all",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Ready)}, CoreErr: errors.New("down")}
			},
			want: acts(),
		},

		// Blocker ordering.
		{
			name: "ready tickets dispatch oldest number first",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 3, ticket.Ready), tk(t, 1, ticket.Ready), tk(t, 2, ticket.Ready)}}
			},
			want: acts("dispatch 03", "dispatch 01", "dispatch 02"), // Tickets arrive sorted from ticket.Load
		},
		{
			name: "waits until every blocker is done",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Done), tk(t, 2, ticket.Review),
					tk(t, 3, ticket.Ready, `blocked_by: ["01"]`),
					tk(t, 4, ticket.Ready, `blocked_by: ["01", "02"]`),
					tk(t, 5, ticket.Ready, `blocked_by: ["09"]`),       // missing blocker
					tk(t, 6, ticket.Ready, `blocked_by: ["00002/01"]`), // other feature, missing
				}}
			},
			want: acts("dispatch 03"),
		},
		{
			name: "blocker in another feature that is done",
			state: func(t *testing.T) State {
				other, err := ticket.Parse(ticket.ID{Feature: 2, Number: 1}, "g", "x", "/x", []byte("---\nstatus: done\n---\n"))
				if err != nil {
					t.Fatal(err)
				}
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Ready, `blocked_by: ["00002/01"]`), other}}
			},
			want: acts("dispatch 01"),
		},
		{
			name: "draft and failed tickets are never dispatched",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Draft), tk(t, 2, ticket.Failed), tk(t, 3, ticket.NeedsInput)}}
			},
			want: acts(),
		},

		// Concurrency cap.
		{
			name: "max_workers caps dispatch",
			state: func(t *testing.T) State {
				return State{Config: cfg(2), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Ready), tk(t, 2, ticket.Ready), tk(t, 3, ticket.Ready)}}
			},
			want: acts("dispatch 01", "dispatch 02"),
			wait: []string{"03 max_workers (2) reached"},
		},
		{
			name: "every active status counts against the cap",
			state: func(t *testing.T) State {
				return State{Config: cfg(4), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.InProgress, `worker: "t1"`), tk(t, 2, ticket.NeedsInput),
					tk(t, 3, ticket.Grading), tk(t, 4, ticket.Review), tk(t, 5, ticket.Ready),
				}, Terminals: []hc.Terminal{worker("t1", 1, true)}}
			},
			want: acts(),
			wait: []string{"05 max_workers (4) reached"},
		},
		{
			name: "done and failed tickets free their slot",
			state: func(t *testing.T) State {
				return State{Config: cfg(1), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Done), tk(t, 2, ticket.Failed), tk(t, 3, ticket.Ready)}}
			},
			want: acts("dispatch 03"),
		},

		// Touches overlap.
		{
			name: "touches overlapping an active ticket wait",
			state: func(t *testing.T) State {
				return State{Config: cfg(5), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.InProgress, `worker: "t1"`, `touches: ["internal/tui/**"]`),
					tk(t, 2, ticket.Ready, `touches: ["internal/tui/view.go"]`),
					tk(t, 3, ticket.Ready, `touches: ["internal/**/*_test.go"]`), // glob vs glob
					tk(t, 4, ticket.Ready, `touches: ["internal/dispatch/**", "cmd/rotor/*.go"]`),
				}, Terminals: []hc.Terminal{worker("t1", 1, true)}}
			},
			want: acts("dispatch 04"),
			wait: []string{"02 touches overlap 00001/01", "03 touches overlap 00001/01"},
		},
		{
			name: "tickets dispatched in the same pass count as active",
			state: func(t *testing.T) State {
				return State{Config: cfg(5), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Ready, `touches: ["cmd/rotor/*.go"]`),
					tk(t, 2, ticket.Ready, `touches: ["cmd/*/main.go"]`),
					tk(t, 3, ticket.Ready, `touches: ["docs/**"]`),
				}}
			},
			want: acts("dispatch 01", "dispatch 03"),
			wait: []string{"02 touches overlap 00001/01"},
		},
		{
			name: "no touches declares nothing and overlaps nothing",
			state: func(t *testing.T) State {
				return State{Config: cfg(5), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.InProgress, `worker: "t1"`, `touches: ["**"]`), tk(t, 2, ticket.Ready),
				}, Terminals: []hc.Terminal{worker("t1", 1, true)}}
			},
			want: acts("dispatch 02"),
		},
		{
			name: "a done ticket's touches don't block",
			state: func(t *testing.T) State {
				return State{Config: cfg(5), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Done, `touches: ["**"]`), tk(t, 2, ticket.Ready, `touches: ["a"]`),
				}}
			},
			want: acts("dispatch 02"),
		},

		// Dead workers.
		{
			name: "live worker: nothing to do",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t1"`)},
					Terminals: []hc.Terminal{worker("t1", 1, true)}}
			},
			want: acts(),
		},
		{
			name: "finished worker is redispatched",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t1"`)},
					Terminals: []hc.Terminal{worker("t1", 1, false)}}
			},
			want: acts("redispatch 01"),
		},
		{
			name: "gone worker is redispatched",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t1"`)}}
			},
			want: acts("redispatch 01"),
		},
		{
			name: "dead worker after a redispatch fails the ticket",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t2"`)},
					Terminals: []hc.Terminal{worker("t2", 1, false)}, Redispatches: map[ticket.ID]int{id(1): 1}}
			},
			want: acts("fail 01"),
		},
		{
			name: "a live replacement next to the dead worker is alive",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t2"`)},
					Terminals: []hc.Terminal{worker("t1", 1, false), worker("t2", 1, true)}}
			},
			want: acts(),
		},
		{
			name: "only in-progress workers are watched",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.NeedsInput, `worker: "t1"`), tk(t, 2, ticket.Review, `worker: "t2"`),
				}}
			},
			want: acts(),
		},
		{
			name: "a grader is not the worker",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t1"`)},
					Terminals: []hc.Terminal{grader("g1", 1)}}
			},
			want: acts("redispatch 01"),
		},
		{
			name: "dead worker redispatch doesn't take a new slot",
			state: func(t *testing.T) State {
				return State{Config: cfg(1), Tickets: []*ticket.Ticket{tk(t, 1, ticket.InProgress, `worker: "t1"`), tk(t, 2, ticket.Ready)}}
			},
			want: acts("redispatch 01"),
			wait: []string{"02 max_workers (1) reached"},
		},

		// Reap.
		{
			name: "done ticket with terminal or worktree is reaped",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Done, `worker: "t1"`), tk(t, 2, ticket.Done), tk(t, 3, ticket.Done),
				}, Terminals: []hc.Terminal{worker("t1", 1, false)}, Worktrees: []string{"/repo", "/proj-wt/00001-02"}}
			},
			want: acts("reap 01", "reap 02"),
		},
		{
			name: "a ready ticket with leftovers waits for a reap",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Ready), tk(t, 2, ticket.Ready)},
					Terminals: []hc.Terminal{worker("t1", 1, true)}, Worktrees: []string{"/proj-wt/00001-02"}}
			},
			want: acts(),
			wait: []string{"01 left over from an earlier worker: terminal t1", "02 left over from an earlier worker: worktree"},
		},

		// Hooks.
		{
			name: "grade and review hooks absent: not planned",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Tickets: []*ticket.Ticket{tk(t, 1, ticket.Grading), tk(t, 2, ticket.Review)}}
			},
			want: acts(),
		},
		{
			name: "grade tickets with no grader running; watch reviews",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Grading: true, Reviewing: true, Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Grading), tk(t, 2, ticket.Grading), tk(t, 3, ticket.Review),
				}, Terminals: []hc.Terminal{grader("g2", 2)}}
			},
			want: acts("watch-review 03", "grade 01"),
		},
		{
			name: "a grader working or blocked is busy; one idle or exited is left to the grade hook",
			state: func(t *testing.T) State {
				working, blocked, idle, exited := grader("g1", 1), grader("g2", 2), grader("g3", 3), grader("g4", 4)
				working.Status = &hc.Status{State: hc.StatusWorking}
				blocked.Status = &hc.Status{State: hc.StatusBlocked, Kind: hc.BlockedPermission}
				idle.Status = &hc.Status{State: hc.StatusIdle}
				exited.State = hc.StateFinished
				return State{Config: cfg(3), Grading: true, Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Grading), tk(t, 2, ticket.Grading), tk(t, 3, ticket.Grading), tk(t, 4, ticket.Grading),
				}, Terminals: []hc.Terminal{working, blocked, idle, exited}}
			},
			want: acts("grade 03", "grade 04"),
		},
		{
			name: "local merge policy: review watched too (it announces the wait for a local merge)",
			state: func(t *testing.T) State {
				c := cfg(3)
				c.MergePolicy = config.MergeLocal
				return State{Config: c, Reviewing: true, Tickets: []*ticket.Ticket{tk(t, 1, ticket.Review)}}
			},
			want: acts("watch-review 01"),
		},

		// Order and backoff.
		{
			name: "pass order: reap, review, grade, dead workers, dispatch",
			state: func(t *testing.T) State {
				return State{Config: cfg(9), Grading: true, Reviewing: true, Tickets: []*ticket.Ticket{
					tk(t, 1, ticket.Ready), tk(t, 2, ticket.InProgress), tk(t, 3, ticket.Grading),
					tk(t, 4, ticket.Review), tk(t, 5, ticket.Done, `worker: "t5"`),
				}, Terminals: []hc.Terminal{worker("t5", 5, false)}}
			},
			want: acts("reap 05", "watch-review 04", "grade 03", "redispatch 02", "dispatch 01"),
		},
		{
			name: "a failed action backs off until its time",
			state: func(t *testing.T) State {
				return State{Config: cfg(3), Now: now, Tickets: []*ticket.Ticket{tk(t, 1, ticket.Ready), tk(t, 2, ticket.Ready), tk(t, 3, ticket.Ready)},
					Backoff: map[ticket.ID]time.Time{id(1): now.Add(time.Minute), id(2): now.Add(-time.Second)}}
			},
			want: acts("dispatch 02", "dispatch 03"),
			wait: []string{"01 dispatch failed; retrying at 15:05:05"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.state(t)
			d := Decide(s)
			if got := render(d.Actions); !slices.Equal(got, tt.want) {
				t.Errorf("actions = %q, want %q", got, tt.want)
			}
			if got := render(Plan(s)); !slices.Equal(got, tt.want) {
				t.Errorf("Plan = %q, Decide = %q", got, tt.want)
			}
			var waits []string
			for _, w := range d.Waiting {
				waits = append(waits, fmt.Sprintf("%02d %s", w.ID.Number, w.Reason))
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

func TestPlanReasons(t *testing.T) {
	s := State{Config: cfg(3), Tickets: []*ticket.Ticket{
		tk(t, 1, ticket.InProgress, `worker: "t1"`), tk(t, 2, ticket.InProgress, `worker: "t2"`),
		tk(t, 3, ticket.InProgress),
	}, Terminals: []hc.Terminal{worker("t2", 2, false)}, Redispatches: map[ticket.ID]int{id(2): 1}}
	got := Plan(s)
	want := []Action{
		{Redispatch, id(1), "worker t1 is gone"},
		{Fail, id(2), "worker t2 exited 1 (exited) after 1 redispatch"},
		{Redispatch, id(3), "no worker"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Plan = %v\nwant %v", got, want)
	}
}

func TestRedispatches(t *testing.T) {
	ev := func(n int, from, to ticket.Status, actor ticket.Actor, detail string) events.Event {
		return events.Event{Ticket: id(n).String(), From: string(from), To: string(to), Actor: string(actor), Detail: detail}
	}
	in, ready, failed := ticket.InProgress, ticket.Ready, ticket.Failed
	evs := []events.Event{
		ev(1, ready, in, ticket.Rotor, "worker t1"),
		ev(1, in, in, ticket.Rotor, "redispatch: worker t1 is gone; worker t2"),
		ev(2, ready, in, ticket.Rotor, "worker t3"),
		ev(2, in, in, ticket.Rotor, "redispatch: x; worker t4"),
		ev(2, in, failed, ticket.Rotor, "died again"),
		ev(2, failed, ready, ticket.Human, ""),
		ev(2, ready, in, ticket.Rotor, "worker t5"), // retried: starts over
		ev(3, in, in, ticket.Human, "redispatch"),   // only rotor's count
		ev(3, ready, in, ticket.Rotor, "worker t6"),
		ev(3, in, in, ticket.Rotor, "something else"),
		{Ticket: "garbage", From: "in-progress", To: "in-progress", Actor: "rotor", Detail: "redispatch"},
	}
	got := Redispatches(evs)
	if len(got) != 1 || got[id(1)] != 1 {
		t.Errorf("Redispatches = %v, want only 00001/01: 1", got)
	}
}
