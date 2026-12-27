package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship"
	"github.com/Charg/rotor/internal/ticket"
)

func newShipCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ship",
		Short: "Build the default branch's newest commit now and deliver it ([ship] in rotor.toml)",
		Args:  cobra.NoArgs,
	}
	var repo, sha string
	cmd.Long = "Ask the board's reconciler to build the default branch's head (or --sha) now, even a commit\n" +
		"whose build failed before. The build runs in a ship terminal on the next pass; follow it with\n" +
		"rotor ship status. Builds also start on their own when the default branch moves."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		rc, err := a.shipRequest(cmd, repo)
		if err != nil {
			return err
		}
		if sha != "" {
			full, err := a.git.Rev(cmd.Context(), rc.Root, sha)
			if err != nil || full == "" {
				return fmt.Errorf("repo %s: no commit %s", rc.Repo, sha)
			}
			sha = full
		}
		if err := ship.RequestBuild(rc.Data, rc.Repo, sha, time.Now()); err != nil {
			return err
		}
		what := "the default branch's head"
		if sha != "" {
			what = ship.Short(sha)
		}
		fmt.Fprintf(a.stdout, "repo %s: build of %s queued\n", rc.Repo, what)
		return nil
	}
	cmd.Flags().StringVar(&repo, "repo", "", "the repo (default: the one this runs in)")
	cmd.Flags().StringVar(&sha, "sha", "", "build this commit instead of the head")
	cmd.AddCommand(newShipDeliverCmd(a), newShipStatusCmd(a), newShipRunCmd(a))
	return cmd
}

func newShipDeliverCmd(a *app) *cobra.Command {
	var repo string
	cmd := &cobra.Command{
		Use:   "deliver [sha]",
		Short: "Deliver a kept build again: the newest, or the one sha names",
		Long: "Queue the delivery of a kept build (the newest by default) with [ship] deliver, replacing any\n" +
			"pending delivery and its retries. The reconciler runs it on its next pass.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := a.shipRequest(cmd, repo)
			if err != nil {
				return err
			}
			if len(rc.Ship.Deliver) == 0 {
				return fmt.Errorf("repo %s: [ship] has no deliver commands", rc.Repo)
			}
			var sha string
			if len(args) == 1 {
				sha = args[0]
			}
			got, err := ship.Redeliver(rc.Data, rc.Repo, sha)
			if err != nil {
				return fmt.Errorf("repo %s: %w", rc.Repo, err)
			}
			fmt.Fprintf(a.stdout, "repo %s: delivery of %s queued\n", rc.Repo, ship.Short(got))
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "the repo (default: the one this runs in)")
	return cmd
}

func newShipStatusCmd(a *app) *cobra.Command {
	var repo string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what was shipped, the build under way or failed, the pending delivery and the kept builds",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rc, err := a.shipRepo(cmd, repo)
			if err != nil {
				return err
			}
			rec, err := ship.Load(rc.Data, rc.Repo)
			if err != nil {
				return err
			}
			return printShipStatus(a.stdout, rc.Repo, rec, asJSON)
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "the repo (default: the one this runs in)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the record as JSON")
	return cmd
}

// shipRequest is shipRepo for a command that asks for a build or delivery: a person's
// (action.PersonOnly), refused for mgmt, the planner, a job's worker and a goal director.
func (a *app) shipRequest(cmd *cobra.Command, repo string) (config.Config, error) {
	if err := action.PersonOnly(os.Getenv, "ask for a build or a delivery"); err != nil {
		return config.Config{}, err
	}
	actor, err := caller()
	if err != nil {
		return config.Config{}, err
	}
	if actor != ticket.Human {
		return config.Config{}, errors.New("only a person may ask for a build or a delivery: ask the person to run it")
	}
	return a.shipRepo(cmd, repo)
}

// newShipRunCmd is what a ship terminal runs: the build or delivery itself, here.
func newShipRunCmd(a *app) *cobra.Command {
	var repo, sha, deliver string
	cmd := &cobra.Command{
		Use:   "run --sha <sha> | --deliver <sha>",
		Short: "Build a commit, or deliver a kept build, here (what a ship terminal runs)",
		Long: "Build commit --sha in the repo's ship worktree with [ship] build, or run [ship] deliver over\n" +
			"the kept build of --deliver, here, holding the project's build lane, and record the outcome.\n" +
			"The reconciler runs it in a terminal of its own; use rotor ship to ask for a build.",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (sha == "") == (deliver == "") {
				return errors.New("give one of --sha and --deliver")
			}
			rc, err := a.shipRepo(cmd, repo)
			if err != nil {
				return err
			}
			// A commit, never a path: the sha names the artifacts directory rotor empties.
			for _, ref := range []*string{&sha, &deliver} {
				if *ref == "" {
					continue
				}
				full, err := a.git.Rev(cmd.Context(), rc.Root, *ref)
				if err != nil || full == "" {
					return fmt.Errorf("repo %s: no commit %s", rc.Repo, *ref)
				}
				*ref = full
			}
			s := ship.Shipper{Config: rc, Git: a.git, Out: a.stdout}
			if deliver != "" {
				_, err := s.Deliver(cmd.Context(), deliver)
				return err
			}
			att, err := s.Build(cmd.Context(), sha)
			if err != nil {
				return err
			}
			if att.Outcome != ship.Built {
				return fmt.Errorf("repo %s: build of %s failed", rc.Repo, ship.Short(sha))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "the repo (default: the one this runs in)")
	cmd.Flags().StringVar(&sha, "sha", "", "build this commit")
	cmd.Flags().StringVar(&deliver, "deliver", "", "deliver the kept build of this commit")
	return cmd
}

// shipRepo is the config of repo (the one the command runs in when ""), refusing one with ship
// off.
func (a *app) shipRepo(cmd *cobra.Command, repo string) (config.Config, error) {
	cfg, err := a.open(cmd.Context())
	if err != nil {
		return config.Config{}, err
	}
	rc := cfg
	if repo != "" {
		if rc, err = cfg.ForRepo(repo); err != nil {
			return config.Config{}, err
		}
	}
	if !rc.Ship.Enabled() {
		return config.Config{}, fmt.Errorf("repo %s: ship is off: add a [ship] section with build commands to %s", rc.Repo, filepath.Join(rc.Root, config.FileName))
	}
	return rc, nil
}
