package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	herdrapp "github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/reconcile"
	"github.com/Charg/rotor/internal/ticket"
	"github.com/Charg/rotor/mod"
)

// doctorReleases is doctor's release lookup in mode: the host-wide cache over the network.
// Tests replace it.
var doctorReleases = func(mode doctor.Mode) doctor.Releases {
	path, err := doctor.CachePath()
	if err != nil {
		path = ""
	}
	return &doctor.Cache{
		Inner: &doctor.Fetcher{GH: doctor.GHCLI{}, HTTP: &http.Client{}, Version: Version()},
		Path:  path,
		Mode:  mode,
	}
}

func newDoctorCmd(a *app) *cobra.Command {
	var refresh, offline bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check that rotor can run here",
		Long: "Check the herdr core and app, git, gh, rotor.toml and its agent and verify commands (each\n" +
			"program is on PATH and a `just <recipe>` recipe exists). Each check prints ok, warn or FAIL\n" +
			"with a fix; the exit status is non-zero if any check fails. Changes nothing. Warns about stale\n" +
			"worktrees (rotor reap --stale). In a project of several\n" +
			"repos (project.toml) it checks each repo under its name and warns for whole-project keys a repo's\n" +
			"rotor.toml sets.\n" +
			"It compares rotor, herdr-core, the herdr app, gh and the agent CLI with their latest releases\n" +
			"and warns for one that is behind, with a fix that follows how it was installed (nix, go install,\n" +
			"...); a version never fails a check. Releases are cached for 6 hours in\n" +
			"$XDG_CACHE_HOME/rotor/releases.json: --refresh looks them up again, --offline (or\n" +
			"ROTOR_NO_UPDATE_CHECK=1) uses only the cache.\n" +
			"The first line is rotor's version.\n" +
			"Refuses to run while any ticket is still in the per-ticket lifecycle rotor no longer runs.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Outside a repository there are no tickets: the git check reports that.
			if cfg, err := a.load(cmd.Context()); err == nil {
				err := ticket.CheckLegacyAt(cfg.Data)
				if _, ok := errors.AsType[*ticket.LegacyError](err); ok {
					return err
				}
			}
			fmt.Fprintln(a.stdout, "rotor", Version())
			d := &doctor.Doctor{
				Dir:      a.dir,
				Git:      a.git,
				Socket:   hc.SocketPath,
				Core:     func(path string) doctor.Core { return hc.New(path) },
				App:      &herdrapp.CLI{},
				GH:       doctor.GHCLI{},
				LookPath: exec.LookPath,
				Recipes:  doctor.JustRecipes,
				Stale:    a.doctorStale,
				ModApp:   mod.AppDir,

				Releases:   doctorReleases(doctor.ResolveMode(refresh, offline)),
				Version:    Version(),
				Executable: os.Executable,
				Exec:       doctor.ExecCommand,
			}
			rs := d.Run(cmd.Context())
			doctor.Print(a.stdout, rs)
			if doctor.Failed(rs) {
				return errors.New("doctor: some checks failed")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "look every tool's latest release up again, ignoring the cache")
	cmd.Flags().BoolVar(&offline, "offline", false, "never touch the network: compare versions with the cached releases only")
	return cmd
}

// doctorStale is doctor's StaleFinder: reconcile.Stale over cfg's project, counted by kind.
// Without a core it looks without terminals.
func (a *app) doctorStale(ctx context.Context, cfg config.Config, core doctor.Core) (doctor.Stale, error) {
	var terms reconcile.Terminals
	if core != nil {
		terms = core
	}
	rep, err := staleReport(ctx, cfg, terms, a.git)
	if err != nil {
		return doctor.Stale{}, err
	}
	s := doctor.Stale{NoTerminals: rep.NoTerminals}
	for _, it := range rep.Items {
		if it.Kind == reconcile.StaleSlot {
			s.OrphanSlots = append(s.OrphanSlots, it.Slot)
		}
	}
	for _, k := range reconcile.StaleKinds {
		if k == reconcile.StaleSlot {
			continue // the slots check reports them
		}
		if n, unsafe := rep.Count(k); n > 0 {
			s.Counts = append(s.Counts, doctor.StaleCount{Noun: k.Noun(n), N: n, Unsafe: unsafe})
		}
	}
	return s, nil
}
