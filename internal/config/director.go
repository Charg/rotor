package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Debounce defaults of a goal director's ticks ([director] quiet and gap).
const (
	DefaultDirectorQuiet = 2 * time.Minute
	DefaultDirectorGap   = 5 * time.Minute
)

// Director is the whole-project [director] section: the agent a goal director's tick runs and how
// its ticks are paced. Triggers coalesce for Quiet after the latest one, and a tick starts at least
// Gap after the last one ended. Stop triggers (internal/director) are never delayed. Command is
// read only through DirectorCommand.
type Director struct {
	Command []string      `toml:"command"`
	Quiet   time.Duration `toml:"quiet"`
	Gap     time.Duration `toml:"gap"`
}

func (d Director) validate() []error {
	var errs []error
	if d.Quiet <= 0 {
		errs = append(errs, fmt.Errorf("director.quiet %s: must be positive", d.Quiet))
	}
	if d.Gap <= 0 {
		errs = append(errs, fmt.Errorf("director.gap %s: must be positive", d.Gap))
	}
	if len(d.Command) > 0 && strings.TrimSpace(d.Command[0]) == "" {
		errs = append(errs, fmt.Errorf("director.command: the program is empty"))
	}
	return errs
}

// DirectorCommand is the command a goal director's tick runs: [director] command, else the
// planner's, else mgmt's. A claude command without SessionPlaceholder gets "--session-id
// {session}" appended, so the tick's session is known (its spend, limit.Check); model, when set
// (goal.md's model), replaces any --model the command has.
func (c Config) DirectorCommand(model string) []string {
	argv := c.Director.Command
	if len(argv) == 0 {
		argv = c.Planner.Command
	}
	if len(argv) == 0 {
		argv = c.Mgmt.Command
	}
	argv = slices.Clone(argv)
	if len(argv) == 0 {
		return nil
	}
	if filepath.Base(argv[0]) == "claude" && !slices.ContainsFunc(argv, func(a string) bool { return strings.Contains(a, SessionPlaceholder) }) {
		argv = append(argv, "--session-id", SessionPlaceholder)
	}
	if model != "" {
		for i := 0; i < len(argv); i++ {
			switch {
			case argv[i] == "--model" && i+1 < len(argv):
				argv = slices.Delete(argv, i, i+2)
				i--
			case strings.HasPrefix(argv[i], "--model="):
				argv = slices.Delete(argv, i, i+1)
				i--
			}
		}
		argv = append(argv, "--model", model)
	}
	return argv
}
