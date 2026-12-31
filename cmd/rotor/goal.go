package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/ticket"
)

// newGoalCmd is the goal command group: goals a director works toward (internal/goal). Every
// subcommand calls an internal/action function, so the board can call the same one.
func newGoalCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "goal", Short: "Write, start, steer and inspect goals a director works toward"}
	group(cmd)
	cmd.AddCommand(newGoalNewCmd(a), newGoalShapeCmd(a), newGoalStartCmd(a), newGoalPauseCmd(a), newGoalResumeCmd(a),
		newGoalBudgetCmd(a), newGoalNoteCmd(a), newGoalStatusCmd(a), newGoalLsCmd(a), newGoalMeasureCmd(a),
		newGoalDoneCmd(a), newGoalAcceptCmd(a), newGoalReopenCmd(a), newGoalAbandonCmd(a), newGoalTickCmd(a))
	return cmd
}

// printGoalEvent prints a goal transition as the job commands print theirs.
func (a *app) printGoalEvent(ev events.Event) {
	fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
}

func newGoalNewCmd(a *app) *cobra.Command {
	var title string
	cmd := &cobra.Command{
		Use:   "new <slug>",
		Short: "Write a draft goal's goal.md skeleton to fill in (not mgmt)",
		Long: "Write goals/<slug>/goal.md in the project's data directory: a draft goal with its fields\n" +
			"commented and its Objective, Done when and Constraints sections to fill in. A draft goal does\n" +
			"nothing until a person runs rotor goal start. mgmt and a job's worker may not create goals.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.NotMgmt(os.Getenv, "create a goal"); err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			g, err := action.NewGoal(data, args[0], title)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "goal %s: draft, %s\n", g.Slug, g.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "the goal's title, in its heading")
	return cmd
}

func newGoalShapeCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "shape <slug>",
		Short: "Open a draft goal's shaping session (the planner's agent, told which goal it shapes), or focus it",
		Long: "Open a draft goal's shaping session: the planner's agent in a tab of its own (s-goal-<slug>) in\n" +
			"the primary repo's main checkout, told by its session start which goal it shapes and to use\n" +
			"the rotor-planner skill. A live one is focused; otherwise its recorded session is resumed when\n" +
			"the transcript still exists, else the planner's command starts fresh. Only a draft goal is\n" +
			"shaped. With no app, it prints how to attach.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			prim, err := cfg.ForRepo("")
			if err != nil {
				return err
			}
			core, err := newCore(cmd.Context())
			if err != nil {
				return err
			}
			res, err := action.ShapeGoal(cmd.Context(), action.Shape{
				Config: prim, App: newApp(), Core: core, Data: cfg.Data, Transcript: cost.Find,
			}, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
}

// goalMove is a goal subcommand taking one slug that moves the goal: guard refuses the wrong
// caller before anything is read.
func (a *app) goalMove(use, short, long string, guard func() error, do func(data string, actor ticket.Actor, slug string) (events.Event, error)) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Long: long,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := guard(); err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := do(data, actor, args[0])
			if err != nil {
				return err
			}
			a.printGoalEvent(ev)
			return nil
		},
	}
}

func personOnly(what string) func() error {
	return func() error { return action.PersonOnly(os.Getenv, what) }
}

func newGoalStartCmd(a *app) *cobra.Command {
	return a.goalMove("start <slug>", "Person only: start a draft goal, so its director begins work",
		"Move a draft goal to active: from then on its director creates and readies jobs toward it.\n"+
			"Only a person starts a goal: it refuses when $ROTOR_ROLE or $ROTOR_JOB is set.",
		personOnly("start a goal"), action.StartGoal)
}

func newGoalPauseCmd(a *app) *cobra.Command {
	var reason string
	cmd := a.goalMove("pause <slug>", "Person or mgmt: hold an active goal (its running jobs finish)",
		"Hold an active goal as paused: no more director ticks, and its running jobs finish. A person\n"+
			"resumes it with rotor goal resume. A person or mgmt may pause; other agents may not.",
		func() error { return action.PersonOrMgmt(os.Getenv, "pause a goal") },
		func(data string, actor ticket.Actor, slug string) (events.Event, error) {
			return action.PauseGoal(data, actor, slug, reason)
		})
	cmd.Flags().StringVar(&reason, "reason", "", "why it is paused (recorded in the event log)")
	return cmd
}

func newGoalResumeCmd(a *app) *cobra.Command {
	return a.goalMove("resume <slug>", "Person only: resume a held goal",
		"Move a held goal back to active. A goal held for its budget resumes only once its budget is\n"+
			"above its spend: raise it with rotor goal budget first. Only a person resumes a goal.",
		personOnly("resume a goal"), action.ResumeGoal)
}

func newGoalBudgetCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "budget <slug> <dollars>",
		Short: "Person only: set a goal's budget (budget.total) in dollars",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.PersonOnly(os.Getenv, "change a goal's budget"); err != nil {
				return err
			}
			dollars, err := action.ParseDollars(args[1])
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := action.SetGoalBudget(data, ticket.Human, args[0], dollars)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s\n", ev.Ticket, ev.Detail)
			return nil
		},
	}
}

func newGoalNoteCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "note <slug> <text>",
		Short: "Append a steering note for a goal's director to read at its next tick",
		Long: "Append a steering note to goals/<slug>/steering.md with an id (n<k>) and the time. The\n" +
			"director's next tick reads it and acknowledges it; a note doesn't wake the director by itself.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			id, err := action.NoteGoal(data, args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: note %s\n", goal.EventKey(args[0]), id)
			return nil
		},
	}
}

// goalStatusText is a goal's status and, when held, why.
func goalStatusText(st action.GoalStatus) string {
	if st.Goal.Hold != "" {
		return string(st.Goal.Status) + " (" + string(st.Goal.Hold) + ")"
	}
	return string(st.Goal.Status)
}

// goalJobCounts is "<n> <status>, ..." over a goal's jobs, in status order.
func goalJobCounts(st action.GoalStatus) string {
	var parts []string
	for _, s := range ticket.Statuses {
		if n := len(st.Jobs[s]); n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+string(s))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

// goalBudgetText is "<spend> spent of <total>", with the share of the budget spent and where the
// warning is: "$42.50 spent of $100 (43%; warns at 80%)".
func goalBudgetText(st action.GoalStatus) string {
	b := st.Goal.Budget
	s := action.Dollars(st.Spend) + " spent of " + action.Dollars(b.Total)
	if b.Total <= 0 {
		return s
	}
	warn := b.Warn
	if warn <= 0 {
		warn = 0.8
	}
	return fmt.Sprintf("%s (%.0f%%; warns at %.0f%%)", s, 100*st.Spend/b.Total, 100*warn)
}

// goalSpendText is the spend by jobs and ticks, and the sessions that count in neither:
// "$40 on jobs (6 sessions), $2.50 on ticks (3 sessions); 1 session without a transcript".
func goalSpendText(sp cost.Spend) string {
	plural := func(n int) string {
		if n == 1 {
			return ""
		}
		return "s"
	}
	s := fmt.Sprintf("%s on jobs (%d session%s), %s on ticks (%d session%s)",
		action.Dollars(sp.Jobs.Dollars.Total), sp.Jobs.Sessions, plural(sp.Jobs.Sessions),
		action.Dollars(sp.Ticks.Dollars.Total), sp.Ticks.Sessions, plural(sp.Ticks.Sessions))
	if sp.Missing > 0 {
		s += fmt.Sprintf("; %d session%s without a transcript", sp.Missing, plural(sp.Missing))
	}
	return s
}

func newGoalStatusCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status <slug>",
		Short: "Print a goal: its definition, its jobs by status and its spend",
		Long: "Print a goal. --json prints the read model the director and the board use: goal.md's fields,\n" +
			"the jobs whose goal field names it, by status, its spend and its last measure.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			st, err := action.GoalStatusOf(data, args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return a.printJSON(st)
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintf(w, "goal:\t%s\n", st.Slug)
			fmt.Fprintf(w, "title:\t%s\n", st.Title)
			fmt.Fprintf(w, "status:\t%s\n", goalStatusText(st))
			fmt.Fprintf(w, "path:\t%s\n", st.Path)
			fmt.Fprintf(w, "done when:\t%s\n", st.Goal.DoneWhen)
			done := st.Goal.Done
			if done == "" {
				done = goal.DoneConfirm
			}
			fmt.Fprintf(w, "done by:\t%s\n", done)
			fmt.Fprintf(w, "budget:\t%s\n", goalBudgetText(st))
			if st.Spend > 0 || st.SpendDetail.Missing > 0 {
				fmt.Fprintf(w, "spend:\t%s\n", goalSpendText(st.SpendDetail))
			}
			if st.Goal.Measure != nil {
				m := "none yet"
				if st.Measure != nil {
					m = st.Measure.String()
				}
				fmt.Fprintf(w, "measure:\t%s (%s)\n", m, st.Goal.Measure.Command)
			}
			if r := st.Measuring; r != nil {
				fmt.Fprintf(w, "measuring:\t%s since %s (terminal %s)\n", shortSHA(r.Head), r.Started.Local().Format(time.DateTime), r.Terminal)
			}
			fmt.Fprintf(w, "jobs:\t%s\n", goalJobCounts(st))
			if err := w.Flush(); err != nil {
				return err
			}
			if err := a.printMeasures(st.Measures); err != nil {
				return err
			}
			var rows [][]string
			for _, s := range ticket.Statuses {
				for _, j := range st.Jobs[s] {
					rows = append(rows, []string{j.ID, string(s), j.Slug, j.CreatedBy})
				}
			}
			if len(rows) == 0 {
				return nil
			}
			slices.SortFunc(rows, func(x, y []string) int { return strings.Compare(x[0], y[0]) })
			fmt.Fprintln(a.stdout)
			w = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tSLUG\tCREATED BY")
			for _, r := range rows {
				fmt.Fprintln(w, strings.Join(r, "\t"))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// measureRows is how many of a goal's latest measure points rotor goal status shows.
const measureRows = 10

// printMeasures prints the last measureRows points of a goal's measure history, newest last:
// time, head and the result or why it has none.
func (a *app) printMeasures(pts []goal.Point) error {
	if len(pts) == 0 {
		return nil
	}
	fmt.Fprintln(a.stdout)
	if n := len(pts) - measureRows; n > 0 {
		fmt.Fprintf(a.stdout, "measure history (last %d of %d):\n", measureRows, len(pts))
		pts = pts[n:]
	}
	w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MEASURED\tHEAD\tRESULT")
	for _, p := range pts {
		res := p.String()
		if p.Err != "" {
			res = "err: " + p.Err
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.TS.Local().Format(time.DateTime), shortSHA(p.Head), res)
	}
	return w.Flush()
}

// shortSHA is a commit's first 12 characters.
func shortSHA(sha string) string { return sha[:min(12, len(sha))] }

func newGoalLsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List goals",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			sts, problems, err := action.GoalStatuses(data)
			if err != nil {
				return err
			}
			for _, p := range problems {
				fmt.Fprintln(a.stderr, "warning:", p.Error())
			}
			if asJSON {
				return a.printJSON(sts)
			}
			if len(sts) == 0 {
				fmt.Fprintln(a.stderr, "no goals under", goal.Dir(data, ""))
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "SLUG\tSTATUS\tSPEND\tJOBS\tTITLE")
			for _, st := range sts {
				fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%s\n", st.Slug, goalStatusText(st), action.Dollars(st.Spend),
					action.Dollars(st.Goal.Budget.Total), goalJobCounts(st), st.Title)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
