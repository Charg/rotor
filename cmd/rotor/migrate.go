package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

func newMigrateCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Move the tracker and rotor's state out of the repository",
		Long: "Move the job directories (<slug>-<NNNNN>/) in the main checkout's .scratch/ to jobs/ and .rotor/\n" +
			"(rotor's state) to state/ in the project's data directory, $XDG_DATA_HOME/rotor/projects/<project>/ (else\n" +
			"~/.local/share/rotor/projects/<project>/), and claim that directory for this checkout. Every\n" +
			"other command but doctor refuses a checkout that still holds them. Other files in .scratch/\n" +
			"aren't rotor's: they stay, and don't make a checkout unmigrated.\n\n" +
			"Refuses, changing nothing, while a board runs, while any job is in-progress, grading, in\n" +
			"review or merging (its agents hold paths into .rotor/), or when the data directory's jobs/ or\n" +
			"state/ already holds files. Prints what it moved.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.load(cmd.Context())
			if err != nil {
				return err
			}
			release, err := legacyLock(cfg.Root)
			if err != nil {
				return err
			}
			defer release()
			if err := checkNoActiveJobs(cfg.Root); err != nil {
				return err
			}
			moves, err := home.Migrate(cfg.Root, cfg.Data)
			for _, m := range moves {
				fmt.Fprintf(a.stdout, "moved %s to %s\n", m.From, m.To)
			}
			if err != nil {
				return err
			}
			if len(moves) == 0 {
				fmt.Fprintf(a.stdout, "nothing to move: %s holds no jobs in %s/ and nothing in %s/\n", cfg.Root, home.LegacyJobs, home.LegacyState)
			}
			if _, err := os.Stat(filepath.Join(cfg.Root, home.LegacyJobs)); err == nil {
				fmt.Fprintf(a.stdout, "left %s in place: what it holds isn't a job (plans and notes go in %s)\n",
					filepath.Join(cfg.Root, home.LegacyJobs), filepath.Join(cfg.Data, home.Jobs))
			}
			fmt.Fprintf(a.stdout, "%s belongs to %s\n", cfg.Data, cfg.Root)
			return nil
		},
	}
}

// legacyLock takes the board lock that a board of a rotor from before the data directory holds,
// <root>/.rotor/lock, without creating it, and keeps it through the move (the open file follows
// its directory). A board of this rotor refuses an unmigrated checkout, so it holds no lock
// that matters here.
func legacyLock(root string) (release func(), err error) {
	path := filepath.Join(root, home.LegacyState, "lock")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	switch {
	case errors.Is(err, syscall.EWOULDBLOCK):
		_ = f.Close()
		return nil, errors.New("a rotor board is running: stop it, then run rotor migrate")
	case err != nil:
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil
}

// activeStatuses are the job statuses whose agents hold paths into .rotor/.
var activeStatuses = []ticket.Status{ticket.InProgress, ticket.Grading, ticket.Review, ticket.Merging}

// checkNoActiveJobs refuses while any job under root's .scratch/ is in an active status. It reads
// them through a temporary data directory whose jobs/ is a link to .scratch/.
func checkNoActiveJobs(root string) error {
	legacy := filepath.Join(root, home.LegacyJobs)
	if _, err := os.Stat(legacy); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	view, err := os.MkdirTemp("", "rotor-migrate-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(view) }()
	if err := os.Symlink(legacy, filepath.Join(view, home.Jobs)); err != nil {
		return err
	}
	store, err := job.Load(view)
	if err != nil {
		return err
	}
	var active []string
	for _, f := range store.Jobs {
		if slices.Contains(activeStatuses, f.Status) {
			active = append(active, fmt.Sprintf("%s (%s)", f.ID(), f.Status))
		}
	}
	if len(active) > 0 {
		return fmt.Errorf("jobs still running: %s; wait for them to finish, or fail them, then run rotor migrate",
			strings.Join(active, ", "))
	}
	return nil
}
