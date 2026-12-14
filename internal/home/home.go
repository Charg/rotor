// Package home resolves rotor's directories in the user's home, following the XDG base directory
// spec on Linux and macOS alike: the user config directory and each project's data directory,
// which holds its jobs (Jobs) and its runtime state (State) outside the repository. It imports no
// rotor package.
package home

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Subdirectories of a project's data directory.
const (
	// Jobs holds the project's jobs, one <slug>-<NNNNN>/ per job.
	Jobs = "jobs"
	// State holds rotor's runtime state: records, the event log, rounds, reports, costs, locks.
	State = "state"
)

// CheckoutFile, in a project's data directory, names the main checkout the directory belongs to.
const CheckoutFile = "checkout"

// JobsEnv names the project's jobs directory (<data>/jobs) in the mgmt and planner terminals, so
// their skills find the tracker without knowing the data directory's layout.
const JobsEnv = "ROTOR_JOBS"

// ProjectEnv overrides the project name a data directory is found by (Project), for a second
// checkout whose rotor.toml names a project another checkout already claimed.
const ProjectEnv = "ROTOR_PROJECT"

// PassEnv adds $ProjectEnv to env when this process has it set, so an agent rotor starts resolves
// the same data directory: the core starts terminals with its own environment, not rotor's. It
// returns env, made when nil and there is something to add.
func PassEnv(env map[string]string) map[string]string {
	v := os.Getenv(ProjectEnv)
	if v == "" {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	env[ProjectEnv] = v
	return env
}

// DataDir is rotor's data directory: $XDG_DATA_HOME/rotor, else (unset or relative)
// ~/.local/share/rotor.
func DataDir() (string, error) {
	return xdg("XDG_DATA_HOME", ".local", "share")
}

// ConfigDir is rotor's config directory: $XDG_CONFIG_HOME/rotor, else (unset or relative)
// ~/.config/rotor.
func ConfigDir() (string, error) {
	return xdg("XDG_CONFIG_HOME", ".config")
}

func xdg(env string, fallback ...string) (string, error) {
	dir := os.Getenv(env)
	// The XDG spec says a relative path is invalid and to be ignored: it would follow each
	// process's working directory (a worker's worktree).
	if dir == "" || !filepath.IsAbs(dir) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%s unset: %w", env, err)
		}
		dir = filepath.Join(append([]string{h}, fallback...)...)
	}
	return filepath.Join(dir, "rotor"), nil
}

// Project is project name's data directory, <DataDir>/projects/<name>.
func Project(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("project %q: not a valid directory name", name)
	}
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "projects", name), nil
}

// Claim records checkout as the main checkout data directory dir belongs to (<dir>/checkout,
// written once). It fails, naming both checkouts and ProjectEnv, when dir already belongs to a
// different checkout that still exists; a checkout that was moved or renamed (its recorded path
// is gone) is taken over. Paths are compared symlink-resolved.
func Claim(dir, checkout string) error {
	abs, err := filepath.Abs(checkout)
	if err != nil {
		return err
	}
	owner, err := liveOwner(dir)
	if err != nil {
		return err
	}
	if owner == "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, CheckoutFile), []byte(abs+"\n"), 0o644)
	}
	return conflict(dir, owner, abs)
}

// Check is Claim without the write: the error Claim would return when dir belongs to a checkout
// other than checkout, else nil (dir unclaimed included).
func Check(dir, checkout string) error {
	abs, err := filepath.Abs(checkout)
	if err != nil {
		return err
	}
	owner, err := liveOwner(dir)
	if err != nil || owner == "" {
		return err
	}
	return conflict(dir, owner, abs)
}

// liveOwner is Owner, but "" when the recorded checkout no longer exists: it was moved or
// renamed, and the next checkout to claim dir takes it over.
func liveOwner(dir string) (string, error) {
	owner, err := Owner(dir)
	if err != nil || owner == "" {
		return owner, err
	}
	if _, err := os.Stat(owner); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return owner, nil
}

func conflict(dir, owner, checkout string) error {
	if same(owner, checkout) {
		return nil
	}
	return fmt.Errorf("%s belongs to the checkout %s, not %s: set $%s to another project name for this checkout",
		dir, owner, checkout, ProjectEnv)
}

// Owner returns the main checkout data directory dir belongs to, or "" when none has claimed it.
func Owner(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, CheckoutFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(b)), err
}

func same(a, b string) bool {
	if a == b {
		return true
	}
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && ra == rb
}
