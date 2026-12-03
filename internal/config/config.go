// Package config loads a project's rotor.toml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// FileName is the config file at the root of the main checkout.
const FileName = "rotor.toml"

// Merge policies.
const (
	MergeAuto  = "auto"
	MergePR    = "pr"
	MergeLocal = "local"
)

// Config is a project's rotor.toml with defaults applied.
type Config struct {
	Project      string   `toml:"project"`
	MaxWorkers   int      `toml:"max_workers"`
	MaxAttempts  int      `toml:"max_attempts"`
	MergePolicy  string   `toml:"merge_policy"`
	WorktreeRoot string   `toml:"worktree_root"`
	Verify       []string `toml:"verify"`
	Worker       Agent    `toml:"worker"`
	Grader       Agent    `toml:"grader"`
	Mgmt         Mgmt     `toml:"mgmt"`

	// Root is the main checkout the config belongs to.
	Root string `toml:"-"`
	// Path is the file the config was read from, or "" when defaults were used.
	Path string `toml:"-"`
}

// Agent configures a herdr agent rotor starts.
type Agent struct {
	Kind   string   `toml:"kind"`
	Args   []string `toml:"args"`
	Prompt string   `toml:"prompt"`
}

// Mgmt configures the manager agent rotor escalates to.
type Mgmt struct {
	Agent string `toml:"agent"`
}

// herdr agent names are [a-z][a-z0-9_-]{0,31}. Worker names are <project>-NNNNN-NN, so the project
// name may use at most 32 - len("-NNNNN-NN") characters.
var projectRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,22}$`)

// Default returns the defaults for a project rooted at root.
func Default(root string) Config {
	return Config{
		Project:      projectName(filepath.Base(root)),
		MaxWorkers:   3,
		MaxAttempts:  3,
		MergePolicy:  MergePR,
		WorktreeRoot: "../{project}-wt",
		Worker:       Agent{Kind: "claude"},
		Grader:       Agent{Kind: "codex"},
		Mgmt:         Mgmt{Agent: "{project}-mgmt"},
		Root:         root,
	}
}

// projectName derives a valid project name from a directory name.
func projectName(base string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	name := strings.TrimLeft(b.String(), "0123456789-_")
	if len(name) > 23 {
		name = name[:23]
	}
	if name == "" {
		name = "project"
	}
	return name
}

// Load reads root/rotor.toml over the defaults. A missing file yields the defaults.
func Load(root string) (Config, error) {
	cfg := Default(root)
	path := filepath.Join(root, FileName)
	md, err := toml.DecodeFile(path, &cfg)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return cfg, cfg.validate()
	case err != nil:
		if perr, ok := errors.AsType[toml.ParseError](err); ok {
			return Config{}, fmt.Errorf("%s:%d:%d: %s", path, perr.Position.Line, perr.Position.Col, perr.Message)
		}
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	cfg.Path = path
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return Config{}, fmt.Errorf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	var errs []error
	if !projectRe.MatchString(c.Project) {
		errs = append(errs, fmt.Errorf("project %q: must match %s", c.Project, projectRe))
	}
	if c.MaxWorkers < 1 {
		errs = append(errs, fmt.Errorf("max_workers %d: must be at least 1", c.MaxWorkers))
	}
	if c.MaxAttempts < 1 {
		errs = append(errs, fmt.Errorf("max_attempts %d: must be at least 1", c.MaxAttempts))
	}
	if !slices.Contains([]string{MergeAuto, MergePR, MergeLocal}, c.MergePolicy) {
		errs = append(errs, fmt.Errorf("merge_policy %q: must be auto, pr or local", c.MergePolicy))
	}
	if c.WorktreeRoot == "" {
		errs = append(errs, errors.New("worktree_root: must not be empty"))
	}
	if c.Worker.Kind == "" {
		errs = append(errs, errors.New("worker.kind: must not be empty"))
	}
	if c.Grader.Kind == "" {
		errs = append(errs, errors.New("grader.kind: must not be empty"))
	}
	return errors.Join(errs...)
}

func (c Config) expand(s string) string {
	return strings.ReplaceAll(s, "{project}", c.Project)
}

// WorktreeDir returns the absolute directory that holds ticket worktrees.
func (c Config) WorktreeDir() string {
	dir := c.expand(c.WorktreeRoot)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(c.Root, dir)
	}
	return filepath.Clean(dir)
}

// MgmtAgent returns the herdr agent name of the manager.
func (c Config) MgmtAgent() string {
	return c.expand(c.Mgmt.Agent)
}
