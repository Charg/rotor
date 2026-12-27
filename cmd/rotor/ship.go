package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ship"
)

func newShipCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ship",
		Short: "Build the default branch's newest commit and deliver it ([ship] in rotor.toml)",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newShipRunCmd(a))
	return cmd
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
