package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/doctor"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

func main() {
	if err := newRootCmd(os.Stdout, os.Stderr).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "rotor:", err)
		os.Exit(1)
	}
}

// app is the state every command shares. Fields are resolved lazily so commands that don't need a
// repository (help, completion) work anywhere.
type app struct {
	dir    string
	stdout io.Writer
	stderr io.Writer
	git    gitx.Git
	// opener opens URLs in the browser (rotor job refs --open); nil is action.BrowserOpener.
	opener action.Opener
}

// root returns the main checkout of the repository containing --dir.
func (a *app) root(ctx context.Context) (string, error) {
	return a.git.MainRoot(ctx, a.dir)
}

// load loads the project of the main checkout containing --dir (config.LoadProject) and returns
// that checkout's repo config, or the primary repo's when the project ($ROTOR_PROJECT) doesn't
// list the checkout. The project is the config's ProjectOf; code working a job takes its repo's
// config (ForRepo). It doesn't check the data directory: only rotor migrate and rotor doctor use
// it. Every other command opens the project (open), except init, which runs checkHome itself
// before setup, as setup may write rotor.toml.
func (a *app) load(ctx context.Context) (config.Config, error) {
	root, err := a.root(ctx)
	if err != nil {
		return config.Config{}, err
	}
	p, err := config.LoadProject(root)
	if err != nil {
		return config.Config{}, err
	}
	if r, ok := p.Checkout(root); ok {
		return r.Config, nil
	}
	return p.Primary().Config, nil
}

// open opens the project of the main checkout containing --dir: its config, whose Root is the
// main checkout (git, the repo's files) and Data the project's data directory (jobs and rotor's
// state). It refuses a checkout that still holds .scratch/ or .rotor/ and a data directory that
// belongs to another checkout (checkHome).
func (a *app) open(ctx context.Context) (config.Config, error) {
	cfg, err := a.load(ctx)
	if err != nil {
		return config.Config{}, err
	}
	if err := checkHome(cfg); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

// checkHome refuses a main checkout that still holds the tracker or rotor's state (run rotor
// migrate) and claims the data directory for it, failing when another checkout has it. A project
// with a project.toml is identified by the repos it lists, so its data directory is never claimed.
func checkHome(cfg config.Config) error { return checkHomeWith(cfg, home.Claim) }

// checkHomeWith is checkHome with how the data directory's owner is checked: home.Claim, or
// home.Check for a command that writes nothing.
func checkHomeWith(cfg config.Config, claim func(dir, checkout string) error) error {
	if err := home.CheckMigrated(cfg.Root); err != nil {
		return err
	}
	if cfg.ProjectOf().Path != "" {
		return nil
	}
	return claim(cfg.Data, cfg.Root)
}

// dirs returns the main checkout and the project's data directory.
func (a *app) dirs(ctx context.Context) (root, data string, err error) {
	cfg, err := a.open(ctx)
	return cfg.Root, cfg.Data, err
}

// data returns the project's data directory: its jobs and rotor's state.
func (a *app) data(ctx context.Context) (string, error) {
	cfg, err := a.open(ctx)
	return cfg.Data, err
}

// project loads the main checkout's config and tickets.
func (a *app) project(ctx context.Context) (config.Config, *ticket.Store, error) {
	cfg, err := a.open(ctx)
	if err != nil {
		return config.Config{}, nil, err
	}
	store, err := ticket.Load(cfg.Data)
	if err != nil {
		return config.Config{}, nil, err
	}
	for _, p := range store.Problems {
		fmt.Fprintln(a.stderr, "warning:", p.Error())
	}
	return cfg, store, nil
}

func newRootCmd(stdout, stderr io.Writer) *cobra.Command {
	a := &app{stdout: stdout, stderr: stderr}
	cmd := &cobra.Command{
		Use:           "rotor",
		Short:         "Ticket board and dispatcher for coding agents running in herdr",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		Version:       Version(),
		// Every command, the board too, logs its events with the director's goal and tick when a
		// goal director's tick runs it, and with neither otherwise.
		PersistentPreRunE: func(*cobra.Command, []string) error { return setEventSource() },
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.openBoard(cmd.Context())
		},
	}
	cmd.SetVersionTemplate("rotor {{.Version}}\n")
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.PersistentFlags().StringVarP(&a.dir, "dir", "C", ".", "run as if started in this directory")
	cmd.AddCommand(newBoardCmd(a), newTicketCmd(a), newJobCmd(a), newGoalCmd(a), newConcernCmd(a), newProposalCmd(a), newDebugCmd(a), newRoleCmd(a), newInboxCmd(a))
	cmd.AddCommand(newInitCmd(a), newDoctorCmd(a), newStatsCmd(a), newMigrateCmd(a), newModCmd(a))
	cmd.AddCommand(newDispatchCmd(a), newReapCmd(a), newGradeCmd(a), newPauseCmd(a), newResumeCmd(a), newLimitCmd(a), newShipCmd(a), newPreviewCmd(a))
	return cmd
}

// cachedLatest is the latest rotor release in doctor's release cache, "" when there is none. It
// reads the cache only, never the network: the board shows it beside rotor's version.
func cachedLatest() string {
	path, err := doctor.CachePath()
	if err != nil {
		return ""
	}
	return doctor.CachedRotor(path)
}
