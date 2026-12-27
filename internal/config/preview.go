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

// DefaultPreviewTimeout bounds each [preview] command when timeout is unset.
const DefaultPreviewTimeout = 30 * time.Minute

// Preview is a repo's [preview] section: how rotor builds a merging job's branch head in the job's
// own worktree before it lands, delivers what the build made, and tears it down once the job is
// done or failed (internal/ship). Without build, previews are off.
type Preview struct {
	// Build are commands run in order, each through sh -c, in the job's worktree at its branch
	// head. They copy what they make into $ROTOR_ARTIFACTS; an empty directory after them is a
	// failed build.
	Build []string `toml:"build"`
	// Deliver are commands run in order, each through sh -c, over a built preview's
	// $ROTOR_ARTIFACTS. A failure is retried with backoff.
	Deliver []string `toml:"deliver"`
	// Teardown are commands run in order, each through sh -c, when the job is reaped (done or
	// failed), with $ROTOR_JOB set: uninstall what the preview put on a device, say. A failure is
	// noted, never retried.
	Teardown []string `toml:"teardown"`
	// When are touches globs: when set, a job whose diff against its base changes no file one of
	// them matches gets no preview, and its PR doesn't wait for one.
	When []string `toml:"when"`
	// Timeout bounds each build, deliver and teardown command.
	Timeout time.Duration `toml:"timeout"`
}

// Enabled reports whether the repo builds previews: it has build commands.
func (p Preview) Enabled() bool { return len(p.Build) > 0 }

// validate checks the [preview] section: deliver and teardown need build, a positive timeout,
// valid when globs.
func (p Preview) validate() []error {
	var errs []error
	if len(p.Deliver) > 0 && !p.Enabled() {
		errs = append(errs, errors.New("preview.deliver: needs preview.build, the commands that make what it delivers"))
	}
	if len(p.Teardown) > 0 && !p.Enabled() {
		errs = append(errs, errors.New("preview.teardown: needs preview.build, the commands that make what it tears down"))
	}
	for _, list := range []struct {
		key  string
		cmds []string
	}{{"preview.build", p.Build}, {"preview.deliver", p.Deliver}, {"preview.teardown", p.Teardown}} {
		for _, c := range list.cmds {
			if strings.TrimSpace(c) == "" {
				errs = append(errs, fmt.Errorf("%s: an empty command", list.key))
			}
		}
	}
	if p.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("preview.timeout %s: must be positive", p.Timeout))
	}
	for _, g := range p.When {
		if err := touches.Valid(g); err != nil {
			errs = append(errs, fmt.Errorf("preview.when %q: %w", g, err))
		}
	}
	return errs
}

// PreviewArtifacts holds the repo's preview builds, one directory per job:
// <data>/state/artifacts/<repo>/preview.
func (c Config) PreviewArtifacts() string {
	return filepath.Join(c.Data, home.State, "artifacts", c.repoName(), "preview")
}
