package main

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/proposal"
)

// newProposalCmd is the proposal command group: a done spike's proposals, triaged by a person or
// the planner.
func newProposalCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "proposal",
		Short: "List and triage the proposals done spikes returned",
		Long: `A spike returns its recommended follow-ups as proposals, kept in proposals/ in its job directory
when it is done, each open until it is triaged. Their IDs are <NNNNN>/P<n>. The planner triages a
spike's proposals with the human (rotor job shape <NNNNN> on the done spike opens a session for it)
and closes each with its outcome: draft one good as written into a draft job, close the rest with
where they went (--jobs for the jobs written from it) or "won't do: <reason>".

Only a person or the planner changes a proposal: close, reopen and draft refuse mgmt, a goal
director, a job's worker and a grader.`,
	}
	cmd.AddCommand(newProposalLsCmd(a), newProposalCloseCmd(a), newProposalReopenCmd(a), newProposalDraftCmd(a))
	return cmd
}

// proposalJSON is the stable machine-readable form of a proposal.
type proposalJSON struct {
	ID      string   `json:"id"`
	Spike   string   `json:"spike"`
	Status  string   `json:"status"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Repo    string   `json:"repo,omitempty"`
	Touches []string `json:"touches"`
	After   []string `json:"after"`
	Outcome string   `json:"outcome,omitempty"`
	Jobs    []string `json:"jobs"`
	Path    string   `json:"path"`
}

func toProposalJSON(p *proposal.Proposal) proposalJSON {
	out := proposalJSON{
		ID: p.ID.String(), Spike: job.FormatSerial(p.ID.Spike), Status: string(p.Status),
		Kind: p.KindName(), Title: p.Title, Repo: p.Repo, Touches: p.Touches, Outcome: p.Outcome,
		Path: p.Path, After: []string{}, Jobs: []string{},
	}
	if out.Touches == nil {
		out.Touches = []string{}
	}
	for _, n := range p.After {
		out.After = append(out.After, proposal.Ref(n))
	}
	for _, n := range p.Jobs {
		out.Jobs = append(out.Jobs, job.FormatSerial(n))
	}
	return out
}

func newProposalLsCmd(a *app) *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "ls [<NNNNN>]",
		Short: "List open proposals across done spikes, or one spike's (--all: closed ones too, with outcomes)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			spike := 0
			if len(args) == 1 {
				n, err := job.ParseSerial(args[0])
				if err != nil {
					return err
				}
				spike = n
			}
			data, err := a.data(cmd.Context())
			if err != nil {
				return err
			}
			list, err := action.ListProposals(data, spike, all)
			if err != nil && list == nil {
				return err
			}
			if err != nil {
				fmt.Fprintln(a.stderr, "warning:", err)
			}
			if asJSON {
				out := []proposalJSON{}
				for _, s := range list {
					for _, p := range s.Proposals {
						out = append(out, toProposalJSON(p))
					}
				}
				return a.printJSON(out)
			}
			if len(list) == 0 {
				fmt.Fprintln(a.stderr, "no open proposals")
				return nil
			}
			w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
			header := "ID\tSTATUS\tKIND\tTITLE"
			if all {
				header += "\tOUTCOME"
			}
			fmt.Fprintln(w, header)
			for _, s := range list {
				for _, p := range s.Proposals {
					line := fmt.Sprintf("%s\t%s\t%s\t%s", p.ID, p.Status, p.KindName(), p.Title)
					if all {
						line += "\t" + or(p.Outcome, "-")
					}
					fmt.Fprintln(w, line)
				}
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&all, "all", false, "include closed proposals, with their outcomes")
	return cmd
}

func newProposalCloseCmd(a *app) *cobra.Command {
	var jobs []string
	cmd := &cobra.Command{
		Use:   `close <NNNNN>/P<n> "<note>"`,
		Short: "Close a proposal with its outcome; --jobs names the jobs written from it (a person or the planner only)",
		Long: `Close a spike's proposal with a note saying where it went: "split into 00091 and 00092",
"folded into 00088", "won't do: <reason>". Every job --jobs names must exist and gets
origin: <NNNNN>/P<n>. Use rotor proposal draft for a proposal good as written.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.ProposalTriager(os.Getenv); err != nil {
				return err
			}
			id, err := proposal.ParseID(args[0])
			if err != nil {
				return err
			}
			serials, err := parseSerials(splitList(jobs))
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
			p, err := action.CloseProposal(data, actor, id, args[1], serials)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: open → closed: %s\n", p.ID, p.Outcome)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&jobs, "jobs", nil, "the jobs written from the proposal, e.g. 00091,00092")
	return cmd
}

// splitList splits comma-separated values, dropping empty ones.
func splitList(values []string) []string {
	var out []string
	for _, v := range values {
		for s := range strings.SplitSeq(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func newProposalReopenCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <NNNNN>/P<n>",
		Short: "Open a closed proposal again (a person or the planner only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.ProposalTriager(os.Getenv); err != nil {
				return err
			}
			id, err := proposal.ParseID(args[0])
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
			p, err := action.ReopenProposal(data, actor, id)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s: closed → open\n", p.ID)
			return nil
		},
	}
}

func newProposalDraftCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "draft <NNNNN>/P<n>",
		Short: "Write a draft job from a proposal and close the proposal into it (a person or the planner only)",
		Long: `Write a draft job from a spike's open proposal, as it is written: its kind, title, touches, repo
and body, blocked_by on the jobs of the proposals it comes after that are already drafted (a note
in the body names the others), and origin: <NNNNN>/P<n>. The proposal closes "drafted as <NNNNN>".
Shape the draft like any other, then ready it with rotor job ready.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := action.ProposalTriager(os.Getenv); err != nil {
				return err
			}
			id, err := proposal.ParseID(args[0])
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
			f, err := action.DraftProposal(cfg.Data, cfg.ProjectOf().Names(), actor, id)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "%s drafted as %s: %s\n", id, f.ID(), f.Path)
			return nil
		},
	}
}
