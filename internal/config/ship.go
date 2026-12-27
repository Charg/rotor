package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/touches"
)

// Ship defaults.
const (
	DefaultShipTimeout = 30 * time.Minute
	DefaultShipKeep    = 5
)

// Ship is a repo's [ship] section: how rotor builds the newest commit of the default branch after
// it moves and delivers what the build made (internal/ship). Without build, ship is off.
type Ship struct {
	// Build are commands run in order, each through sh -c, in the repo's ship worktree, detached at
	// the commit to ship. They copy what they make into $ROTOR_ARTIFACTS; an empty directory after
	// them is a failed build.
	Build []string `toml:"build"`
	// Deliver are commands run in order, each through sh -c in the ship worktree, over a build's
	// $ROTOR_ARTIFACTS. A failure is retried with backoff.
	Deliver []string `toml:"deliver"`
	// When are touches globs: when set, a move of the default branch that changes no file one of
	// them matches is recorded as shipped without a build.
	When []string `toml:"when"`
	// Timeout bounds each build and deliver command.
	Timeout time.Duration `toml:"timeout"`
	// Keep is how many builds' artifacts rotor keeps per repo; older ones are deleted.
	Keep int `toml:"keep"`
}

// Enabled reports whether the repo ships: it has build commands.
func (s Ship) Enabled() bool { return len(s.Build) > 0 }

// validate checks the [ship] section: deliver needs build, keep at least 1, a positive timeout,
// valid when globs.
func (s Ship) validate() []error {
	var errs []error
	if len(s.Deliver) > 0 && !s.Enabled() {
		errs = append(errs, errors.New("ship.deliver: needs ship.build, the commands that make what it delivers"))
	}
	for _, list := range []struct {
		key  string
		cmds []string
	}{{"ship.build", s.Build}, {"ship.deliver", s.Deliver}} {
		for _, c := range list.cmds {
			if strings.TrimSpace(c) == "" {
				errs = append(errs, fmt.Errorf("%s: an empty command", list.key))
			}
		}
	}
	if s.Keep < 1 {
		errs = append(errs, fmt.Errorf("ship.keep %d: must be at least 1", s.Keep))
	}
	if s.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("ship.timeout %s: must be positive", s.Timeout))
	}
	for _, g := range s.When {
		if err := touches.Valid(g); err != nil {
			errs = append(errs, fmt.Errorf("ship.when %q: %w", g, err))
		}
	}
	return errs
}

// ShipWorktree is the repo's persistent ship worktree: <worktree_root>/ship, or ship-<repo> in a
// project of several repos (their worktree roots may be one directory). Only internal/ship makes
// and moves it.
func (c Config) ShipWorktree() string {
	name := "ship"
	if c.MultiRepo() {
		name += "-" + c.repoName()
	}
	return filepath.Join(c.WorktreeDir(), name)
}

// ShipArtifacts holds the repo's kept ship builds, one directory per commit:
// <data>/state/artifacts/<repo>/ship.
func (c Config) ShipArtifacts() string {
	return filepath.Join(c.Data, home.State, "artifacts", c.repoName(), "ship")
}

// repoName is c.Repo, or for a config built by hand without one its checkout's name.
func (c Config) repoName() string {
	if c.Repo != "" {
		return c.Repo
	}
	return projectName(filepath.Base(c.Root))
}
