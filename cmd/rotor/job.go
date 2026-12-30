package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/proposal"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/ticket"
)

// newJobCmd is the job command group.
func newJobCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{Use: "job", Short: "Inspect and move jobs"}
	group(cmd)
	cmd.AddCommand(newJobLsCmd(a), newJobShowCmd(a), newJobNewCmd(a), newJobReadyCmd(a), newJobRetryCmd(a), newJobFailCmd(a), newJobParkCmd(a), newJobRelateCmd(a), newJobSupersedeCmd(a), newJobSubmitCmd(a), newJobMergeCmd(a),
		newJobAskCmd(a), newJobAnswerCmd(a), newJobLogCmd(a), newJobFocusCmd(a), newJobReportCmd(a), newJobWaiveCmd(a), newJobShapeCmd(a),
		newJobRefsCmd(a), newJobTellCmd(a))
	return cmd
}

// jobs loads the main checkout's jobs, warning about any that failed to load.
func (a *app) jobs(ctx context.Context) (*job.Store, error) {
	_, store, err := a.projectJobs(ctx)
	return store, err
}

// projectJobs loads the project and its jobs, warning about any that failed to load.
func (a *app) projectJobs(ctx context.Context) (*config.Project, *job.Store, error) {
	cfg, err := a.open(ctx)
	if err != nil {
		return nil, nil, err
	}
	store, err := job.Load(cfg.Data)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range store.Problems {
		fmt.Fprintln(a.stderr, "warning:", p.Error())
	}
	return cfg.ProjectOf(), store, nil
}

// repoOf is the name of the repo job f works in: its repo field, else the project's primary.
func repoOf(p *config.Project, f *job.Job) string {
	if f.Repo != "" {
		return f.Repo
	}
	return p.Primary().Name
}

// jobJSON is the stable machine-readable form of a job.
type jobJSON struct {
	ID        string        `json:"id"`
	Slug      string        `json:"slug"`
	Title     string        `json:"title"`
	Status    ticket.Status `json:"status"`
	Derived   bool          `json:"derived"`
	Kind      string        `json:"kind"`
	BlockedBy []string      `json:"blocked_by"`
	// MergesAfter are the jobs it doesn't merge before.
	MergesAfter []string `json:"merges_after"`
	// Refs and Closes are the external tracker issues it relates to and finishes, as written.
	Refs     []string `json:"refs"`
	Closes   []string `json:"closes"`
	Attempts int      `json:"attempts"`
	Worker   string   `json:"worker"`
	Branch   string   `json:"branch"`
	Worktree string   `json:"worktree"`
	PR       string   `json:"pr"`
	Path     string   `json:"path"`
	// Repo is the repo the job works in, its repo field or else the project's primary.
	Repo string `json:"repo"`
	// Goal is the goal the job works toward and CreatedBy who wrote it, both omitted when unset.
	Goal      string       `json:"goal,omitempty"`
	CreatedBy string       `json:"created_by,omitempty"`
	Tickets   []ticketJSON `json:"tickets"`
}

func jobToJSON(p *config.Project, f *job.Job) jobJSON {
	tickets := make([]ticketJSON, len(f.Tickets))
	for i, t := range f.Tickets {
		tickets[i] = toJSON(t)
	}
	return jobJSON{
		ID: f.ID(), Slug: f.Slug, Title: f.Title(), Status: f.Status, Derived: f.Derived, Kind: f.Kind,
		BlockedBy: blockers(f), MergesAfter: serials(f.MergesAfter),
		Refs: nonNil(f.Refs), Closes: nonNil(f.Closes), Attempts: f.Attempts, Worker: f.Worker, Branch: f.Branch,
		Worktree: f.Worktree, PR: f.PR, Path: f.Path, Repo: repoOf(p, f), Goal: f.Goal, CreatedBy: f.CreatedBy,
		Tickets: tickets,
	}
}

func blockers(f *job.Job) []string { return serials(f.BlockedBy) }
func serials(ns []int) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = job.FormatSerial(n)
	}
	return out
}

func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newJobLsCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, store, err := a.projectJobs(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				out := make([]jobJSON, len(store.Jobs))
				for i, f := range store.Jobs {
					out[i] = jobToJSON(p, f)
				}
				return a.printJSON(out)
			}
			if len(store.Jobs) == 0 {
				fmt.Fprintln(a.stderr, "no jobs under", store.Data+"/"+home.Jobs)
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			// A project with more than one repo shows each job's.
			repo := func(f *job.Job) string {
				if !p.Multi() {
					return ""
				}
				return repoOf(p, f) + "\t"
			}
			head := "ID\tSTATUS\tTICKETS\tSLUG\tBLOCKED BY"
			if p.Multi() {
				head = "ID\tSTATUS\tREPO\tTICKETS\tSLUG\tBLOCKED BY"
			}
			fmt.Fprintln(w, head)
			for _, f := range store.Jobs {
				fmt.Fprintf(w, "%s\t%s\t%s%d/%d done\t%s\t%s\n", f.ID(), statusText(f), repo(f),
					f.DoneTickets(), len(f.Tickets), f.Slug, strings.Join(blockers(f), ","))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// statusText marks a status derived from the tickets with a trailing "*" and the inbox as such.
func statusText(f *job.Job) string {
	s := string(f.Status)
	if f.Derived {
		s += "*"
	}
	if f.Kind != "" {
		s += " (" + f.Kind + ")"
	}
	return s
}

// prText is job serial's PR as show prints it: the merge watcher's snapshot summary (URL and
// status), else recorded, the PR recorded on the job (or ""). A snapshot of another PR than the
// recorded one is out of date and ignored.
func prText(data string, serial int, recorded string) string {
	s, ok, err := merge.LoadPRSnapshot(data, ticket.JobID(serial))
	if err != nil || !ok || (recorded != "" && s.URL != recorded) {
		return recorded
	}
	return s.Summary(time.Now())
}

func newJobShowCmd(a *app) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <NNNNN>",
		Short: "Print one job and its tickets",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			p, store, err := a.projectJobs(cmd.Context())
			if err != nil {
				return err
			}
			f := store.Get(serial)
			if f == nil {
				return fmt.Errorf("no job %s", job.FormatSerial(serial))
			}
			if asJSON {
				return a.printJSON(jobToJSON(p, f))
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintf(w, "job:\t%s %s\n", f.ID(), f.Slug)
			fmt.Fprintf(w, "title:\t%s\n", f.Title())
			fmt.Fprintf(w, "status:\t%s\n", statusText(f))
			fmt.Fprintf(w, "spec:\t%s\n", f.Path)
			if p.Multi() {
				fmt.Fprintf(w, "repo:\t%s\n", repoOf(p, f))
			}
			for _, kv := range [][2]string{
				{"goal", f.Goal}, {"created by", f.CreatedBy},
				{"blocked by", strings.Join(blockers(f), ",")},
				{"merges after", strings.Join(serials(f.MergesAfter), ",")},
				{"closes", strings.Join(f.Closes, " ")}, {"refs", strings.Join(f.Refs, " ")},
				{"worker", f.Worker}, {"branch", f.Branch}, {"worktree", f.Worktree}, {"pr", prText(store.Data, f.Serial, f.PR)},
			} {
				if kv[1] != "" {
					fmt.Fprintf(w, "%s:\t%s\n", kv[0], kv[1])
				}
			}
			if f.Attempts > 0 {
				fmt.Fprintf(w, "attempts:\t%d\n", f.Attempts)
			}
			fmt.Fprintf(w, "tickets:\t%d/%d done\n", f.DoneTickets(), len(f.Tickets))
			if err := w.Flush(); err != nil {
				return err
			}
			if len(f.Tickets) == 0 {
				return nil
			}
			fmt.Fprintln(a.stdout)
			w = tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tTITLE")
			for _, t := range f.Tickets {
				fmt.Fprintf(w, "%s\t%s\t%s\n", t.ID, t.Status, t.Title)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newJobNewCmd(a *app) *cobra.Command {
	var kind, slug, title, repo string
	cmd := &cobra.Command{
		Use:   "new --kind <kind> --slug <slug>",
		Short: "Create a draft job: pick the next serial under rotor's lock and write its spec.md skeleton",
		Long: "Create a draft job: under rotor's lock, pick the next serial (one more than the highest job's)\n" +
			"and write <slug>-<NNNNN>/spec.md in the project's jobs/, a draft skeleton with the sections the\n" +
			"kind needs. It prints the serial and the spec's path; fill in the spec (and tickets) and ready\n" +
			"it with rotor job ready. Run from a goal director's tick ($ROTOR_ROLE=director), the job gets\n" +
			"goal: $ROTOR_GOAL and created_by: tick $ROTOR_TICK. A job's worker may not create jobs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			actor, err := caller()
			if err != nil {
				return err
			}
			if actor == ticket.Worker {
				return errors.New("a job's worker may not create jobs: raise a concern with rotor concern instead")
			}
			g, tick, err := directorTick(actor)
			if err != nil {
				return err
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			f, err := action.NewJob(cfg.Data, cfg.ProjectOf().Names(), job.NewRequest{
				Kind: kind, Slug: slug, Title: title, Repo: repo, Goal: g, Tick: tick, Actor: actor,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s %s\n", f.ID(), f.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", job.KindFeature, "the job's kind: "+strings.Join(job.DispatchedKinds(), ", "))
	cmd.Flags().StringVar(&slug, "slug", "", "the job's slug: a few lowercase words joined by - (required)")
	cmd.Flags().StringVar(&title, "title", "", "the job's title, in the spec's heading")
	cmd.Flags().StringVar(&repo, "repo", "", "the project's repo the job works in (default: the primary)")
	_ = cmd.MarkFlagRequired("slug")
	return cmd
}

func newJobReadyCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "ready <NNNNN>",
		Short: "Mark a draft or failed job, and every draft ticket in it, ready for dispatch",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			if err := directorMay(cfg.Data, serial, action.VerbReady); err != nil {
				return err
			}
			res, err := action.ReadyJob(cfg.Data, cfg.ProjectOf().Names(), cfg.Tracker.Key, actor, serial)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
}

func newJobRetryCmd(a *app) *cobra.Command {
	var fresh bool
	cmd := &cobra.Command{
		Use:   "retry <NNNNN>",
		Short: "Send a failed job back to ready: its next worker resumes on its branch and worktree",
		Long: "Send a failed job back to ready with its attempts reset (board key R). Its next dispatch\n" +
			"resumes it: rotor closes the job's old terminals (worker, graders, reviewers, judge) and review\n" +
			"worktrees, keeps its branch and worktree, and tells the new worker why the job failed, the\n" +
			"spec's ## Comments and the waiting feedback. With --fresh it starts over instead: the job is\n" +
			"reaped first (a branch with commits is backed up to rotor/backup/<NNNNN>), so the next dispatch\n" +
			"cuts a fresh branch. --fresh needs the board lock: from a running board, reap (D) then retry (R).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			// The director check comes first: a refused tick never needs the core or board lock.
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			if err := directorMay(cfg.Data, serial, action.VerbRetry); err != nil {
				return err
			}
			if !fresh {
				res, err := action.RetryJob(cfg.Data, cfg.ProjectOf().Names(), cfg.Tracker.Key, actor, serial)
				if err != nil {
					return err
				}
				fmt.Fprintln(a.stdout, res)
				return nil
			}
			d, release, err := a.dispatcher(cmd.Context())
			if err != nil {
				return err
			}
			defer release()
			res, reaped, err := action.RetryFresh(cmd.Context(), d, d.Config.ProjectOf().Names(), d.Config.Tracker.Key, actor, serial)
			if reaped != "" {
				fmt.Fprintln(a.stdout, reaped)
			}
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
	cmd.Flags().BoolVar(&fresh, "fresh", false, "start over: reap the job (backing up its branch) before readying it")
	return cmd
}

func newJobFailCmd(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "fail <NNNNN>",
		Short: "Mark a job failed",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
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
			if err := directorMay(data, serial, action.VerbFail); err != nil {
				return err
			}
			ev, err := action.FailJob(data, actor, serial, reason)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why the job failed (recorded in the event log)")
	return cmd
}

// directorMay refuses a goal director's tick verb on job serial unless the job is one it created
// (action.DirectorMay). Anyone else passes without the job being read.
func directorMay(data string, serial int, verb action.Verb) error {
	if !action.IsDirector(os.Getenv) {
		return nil
	}
	f, err := job.Find(data, serial)
	if err != nil {
		return err
	}
	return action.DirectorMay(os.Getenv, f, verb)
}

func newJobRelateCmd(a *app) *cobra.Command {
	var blockedBy, mergesAfter []string
	cmd := &cobra.Command{
		Use:   "relate <NNNNN> --blocked-by|--merges-after <NNNNN>",
		Short: "Add jobs to a draft (or never-dispatched ready) job's blocked_by or merges_after",
		Long: "Add jobs to a job's blocked_by (it isn't dispatched until they are done) or merges_after (it\n" +
			"doesn't merge before them). Only a draft job, or a ready one rotor hasn't dispatched yet, is\n" +
			"related, and the result gets the readying checks (no self, no missing job, no job in both, no\n" +
			"cycle). It is the one way a goal director's tick points a job it created at any other job.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			bb, err := parseSerials(blockedBy)
			if err != nil {
				return err
			}
			ma, err := parseSerials(mergesAfter)
			if err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			if actor == ticket.Worker {
				return errors.New("a job's worker may not relate jobs: raise a concern with rotor concern instead")
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if err := directorMay(data, serial, action.VerbEdit); err != nil {
				return err
			}
			res, err := action.RelateJob(data, actor, serial, bb, ma)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&blockedBy, "blocked-by", nil, "jobs that must be done before it is dispatched (repeat or comma-separate)")
	cmd.Flags().StringSliceVar(&mergesAfter, "merges-after", nil, "jobs it doesn't merge before (repeat or comma-separate)")
	return cmd
}

// parseSerials parses job serials.
func parseSerials(args []string) ([]int, error) {
	out := make([]int, 0, len(args))
	for _, s := range args {
		n, err := job.ParseSerial(strings.TrimSpace(s))
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func newJobSupersedeCmd(a *app) *cobra.Command {
	var by []string
	cmd := &cobra.Command{
		Use:   "supersede <NNNNN> --by <NNNNN>[,<NNNNN>...]",
		Short: "Replace a failed job with others: it becomes superseded, and its dependents wait on them",
		Long: "Supersede a failed job: it moves to superseded (final) with superseded_by set to the jobs\n" +
			"given with --by, which must exist. A job blocked by it, or merging after it, then waits until\n" +
			"all of them are done. rotor reaps it, backing up its branch to rotor/backup/<NNNNN>. A goal\n" +
			"director's tick may supersede only jobs it created.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			ns, err := parseSerials(by)
			if err != nil {
				return err
			}
			if len(ns) == 0 {
				return errors.New("--by is required: name the jobs that replace it")
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			if err := directorMay(data, serial, action.VerbSupersede); err != nil {
				return err
			}
			ev, err := action.SupersedeJob(data, actor, serial, ns)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s (%s)\n", ev.Ticket, ev.From, ev.To, ev.Detail)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&by, "by", nil, "the jobs that replace it (repeat or comma-separate; required)")
	return cmd
}

func newJobParkCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "park <NNNNN>",
		Short: "Move a ready or failed job rotor never dispatched back to draft, with its ready tickets",
		Long: "Park a ready job, or a failed one rotor never dispatched: it goes back to draft with its\n" +
			"ready tickets, as if never readied, so rotor won't dispatch it. Readying it later is an\n" +
			"ordinary ready, not a retry. A job that has been dispatched before is refused: fail a\n" +
			"ready one instead, and retry a failed one (rotor job retry, or retry --fresh).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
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
			if err := directorMay(data, serial, action.VerbPark); err != nil {
				return err
			}
			res, err := action.ParkJob(data, actor, serial)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", res.Event.Ticket, res.Event.From, res.Event.To)
			return nil
		},
	}
}

func newJobWaiveCmd(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "waive <NNNNN> --reason <why>",
		Short: "Person only: waive code review, moving a job in review or failed at review to merging",
		Long: "Waive code review: a job in review, or one that failed at review, moves straight to merging.\n" +
			"The reason goes in the event log and the PR body's Review notes, which list the last\n" +
			"report's blocking findings as waived. Review agents still running are stopped and their\n" +
			"worktrees removed. Only a person waives: it refuses when $ROTOR_ROLE or $ROTOR_JOB is set.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.PersonOnly(os.Getenv, "waive review"); err != nil {
				return err
			}
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			if strings.TrimSpace(reason) == "" {
				return errors.New("--reason is required: say why review is waived (it goes in the event log and the PR body)")
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			// No board lock: a running board holds it, and stopping review only closes this job's
			// review terminals and removes its review worktrees, after the job left review.
			var stop action.ReviewStopper
			if core, err := newCore(cmd.Context()); err != nil {
				fmt.Fprintln(a.stderr, "warning:", err, "(review agents not stopped: rotor reap removes what is left)")
			} else {
				stop = &review.Stage{D: &dispatch.Dispatcher{Config: cfg, Core: core, App: newApp(), Git: a.git}}
			}
			res, err := action.WaiveJob(cmd.Context(), cfg.Data, ticket.Human, serial, reason, stop)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.stdout, res.String())
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why review is waived (required; recorded in the event log and the PR body)")
	return cmd
}

func newJobSubmitCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "submit [<NNNNN>]",
		Short: "Job worker only: submit the job for grading once every ticket is done (or, with no tickets, once a \"Rotor-Ticket: <NNNNN>\" commit is on its branch)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := workerJob(args)
			if err != nil {
				return err
			}
			cfg, err := a.open(cmd.Context())
			if err != nil {
				return err
			}
			root, data := cfg.Root, cfg.Data
			// internal/job can't import internal/merge: the replies to a PR review round are checked here.
			if err := merge.CheckReplies(data, serial); err != nil {
				return err
			}
			// Nor internal/proposal, which imports internal/job: a spike's proposals and conclusion too.
			if err := checkReport(data, cfg.ProjectOf().Names(), serial); err != nil {
				return err
			}
			ev, err := job.Submit(cmd.Context(), gitx.Git{}, root, data, serial)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
}

// checkReport refuses to submit job serial, when its kind delivers a report (a spike), until its
// result has a "## Conclusion" and the proposals in its $ROTOR_PROPOSALS pass proposal.Check,
// naming every problem. A missing result is left to job.Submit.
func checkReport(data string, repos []string, serial int) error {
	f, err := job.Find(data, serial)
	if err != nil {
		return err
	}
	if f.Playbook().Deliverable != job.DeliverReport {
		return nil
	}
	var problems []string
	result, err := os.ReadFile(job.ResultPath(data, serial))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case job.Conclusion(result) == "":
		problems = append(problems, fmt.Sprintf("the result %s has no %q section: sum up the answer in one or two lines",
			job.ResultPath(data, serial), "## "+job.ConclusionHeading))
	}
	dir := proposal.Dir(data, serial)
	if err := proposal.Check(dir, repos); err != nil {
		for line := range strings.SplitSeq(err.Error(), "\n") {
			problems = append(problems, "proposal "+line)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("not submitted (proposals in %s):\n  - %s", dir, strings.Join(problems, "\n  - "))
	}
	return nil
}

// workerJob returns $ROTOR_JOB for a job-worker-only command. args may repeat that
// serial but not name another.
func workerJob(args []string) (int, error) {
	serial, err := jobScope()
	if err != nil {
		return 0, err
	}
	if serial == 0 {
		return 0, fmt.Errorf("worker-only command: $%s is not set", envJob)
	}
	if len(args) > 0 {
		n, err := job.ParseSerial(args[0])
		if err != nil {
			return 0, err
		}
		if n != serial {
			return 0, fmt.Errorf("worker for job %s may not act on job %s",
				job.FormatSerial(serial), job.FormatSerial(n))
		}
	}
	return serial, nil
}

func newJobAskCmd(a *app) *cobra.Command {
	var on string
	cmd := &cobra.Command{
		Use:   "ask <question>",
		Short: "Job worker only: ask the human a question and wait for the answer",
		Long: `Ask the human a question about the job in $ROTOR_JOB and move the job to needs-input.
The question is recorded under ## Question in the ticket named with --ticket, else in the spec.
Stop after asking: the answer arrives as a message.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := workerJob(nil)
			if err != nil {
				return err
			}
			n := 0
			if on != "" {
				if n, err = jobTicket(serial, on); err != nil {
					return err
				}
			}
			text, err := nonEmpty("question", args[0])
			if err != nil {
				return err
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			ev, err := job.Ask(data, serial, n, text)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", ev.Ticket, ev.From, ev.To)
			return nil
		},
	}
	cmd.Flags().StringVar(&on, "ticket", "", "the ticket (<NN>) the question is about; it is recorded there")
	return cmd
}

func newJobAnswerCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "answer <NNNNN> <answer>",
		Short: "Answer a job worker's question, resume the job and relay the answer to the worker",
		Long: `Answer a job worker's question: record the answer beside the question (in the ticket it was
asked on, else in the spec), move the job back to in-progress and send the answer to the
worker. If the worker is busy or gone, the answer waits and the board's reconciler delivers it (or
hands it to the worker that replaces a dead one).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			serial, err := job.ParseSerial(args[0])
			if err != nil {
				return err
			}
			text, err := action.AnswerText(args[1])
			if err != nil {
				return err
			}
			actor, err := caller()
			if err != nil {
				return err
			}
			if actor != ticket.Human {
				// Refuse before talking to the core; AnswerJob would refuse too. Only a
				// dispatched kind reaches needs-input, so the job's rules decide.
				return job.Check(job.KindFeature, ticket.NeedsInput, ticket.InProgress, actor)
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			core, err := newCore(cmd.Context())
			if err != nil {
				fmt.Fprintln(a.stderr, "warning:", err)
				core = nil
			}
			res, err := action.AnswerJob(cmd.Context(), data, core, actor, serial, text)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: %s → %s\n", res.Event.Ticket, res.Event.From, res.Event.To)
			fmt.Fprintln(a.stdout, "  "+res.String())
			return nil
		},
	}
}
