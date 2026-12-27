package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/touches"
)

// FileName is the config file at the root of the main checkout.
const FileName = "rotor.toml"

// Merge policies.
const (
	MergeAuto  = "auto"
	MergePR    = "pr"
	MergeLocal = "local"
)

// Local accept modes (local_accept): who lands a reviewed job under merge_policy local.
const (
	// AcceptHuman: a person accepts each job (the board's m, rotor job merge).
	AcceptHuman = "human"
	// AcceptAuto: the merge watcher lands each job itself; needs merge_policy local and local_push.
	AcceptAuto = "auto"
)

// Config is a project's rotor.toml with defaults applied.
type Config struct {
	Project    string `toml:"project"`
	MaxWorkers int    `toml:"max_workers"`
	// AdhocWeight is the weight of ad-hoc jobs (those of no running goal) when goals share
	// max_workers (goal.Shares); 0 gives them no share of their own, only borrowed slots.
	AdhocWeight int `toml:"adhoc_weight"`
	MaxAttempts int `toml:"max_attempts"`
	// MaxPRRounds caps the times an open PR is sent back to its worker for a reason that isn't
	// failing checks (a conflict, requested changes). They don't count against MaxAttempts.
	MaxPRRounds int `toml:"max_pr_rounds"`
	// RespondToReviews: rotor sends every review on an open PR's head that requests changes or
	// comments (not its own gh account's) to the worker, which triages each point and replies; rotor
	// posts the replies after the next push. Off, rotor doesn't act on PR reviews at all.
	RespondToReviews bool `toml:"respond_to_reviews"`
	// TrustedReviewers are the logins, beyond the repository's owners, members and collaborators,
	// whose PR reviews rotor acts on. An entry ending in "[bot]" matches only a Bot account.
	TrustedReviewers []string `toml:"trusted_reviewers"`
	// MaxReviewRounds caps the times code review sends a job back to its worker with changes
	// requested before the job fails. Review rounds don't count against MaxAttempts.
	MaxReviewRounds int `toml:"max_review_rounds"`
	// StallAfter is how long an open PR may sit with the same head and merge state before rotor
	// tells mgmt it has stalled.
	StallAfter time.Duration `toml:"stall_after"`
	// UsageLimitBackoff is how long the account hold (internal/limit) for a usage limit lasts
	// after the refusal that raised it; ThrottleBackoff the same for server throttling.
	UsageLimitBackoff time.Duration `toml:"usage_limit_backoff"`
	ThrottleBackoff   time.Duration `toml:"throttle_backoff"`
	MergePolicy       string        `toml:"merge_policy"`
	// LocalSquash and LocalPush apply only under an effective merge_policy of local (merge.MergeLocal).
	// LocalSquash lands an accepted job on the default branch as one commit; LocalPush pushes what
	// landed to the remote's default branch (never forced) before the main checkout moves.
	LocalSquash bool `toml:"local_squash"`
	LocalPush   bool `toml:"local_push"`
	// LocalAccept is who lands a job in merging under merge_policy local: AcceptHuman (default) or
	// AcceptAuto, where the merge watcher lands it itself (needs merge_policy local and local_push).
	LocalAccept  string   `toml:"local_accept"`
	WorktreeRoot string   `toml:"worktree_root"`
	Verify       []string `toml:"verify"`
	// Setup are commands run in order, each through sh -c, in a job's freshly created worktree
	// before its worker starts. The first failure fails the dispatch.
	Setup []string `toml:"setup"`
	// Teardown are commands run in order, each through sh -c, in a job's worktree just before
	// rotor removes it (reap, or dispatch's undo once setup has started). A failure never keeps
	// the worktree.
	Teardown []string `toml:"teardown"`
	// SharedTouches are touches globs of paths many jobs may change at once (a config struct, its
	// schema, its docs table). The overlap check ignores a job's touches entries they cover
	// (touches.Covered), so jobs that share only those paths run together; jobs still declare them.
	SharedTouches []string `toml:"shared_touches"`
	// DiffHolds: a job in merging holds a ready job back only when its branch's real diff (files
	// added, changed or deleted since it forked from <remote>/<default>) reaches the ready job's
	// touches, not by its declared touches. Jobs in any other active status hold by declared
	// touches either way.
	DiffHolds bool  `toml:"diff_holds"`
	Worker    Agent `toml:"worker"`
	Grader    Agent `toml:"grader"`
	Mgmt      Agent `toml:"mgmt"`
	// Planner is the human's tab for planning jobs. Its command defaults to mgmt's.
	Planner Agent `toml:"planner"`
	// Tracker is the whole-project [tracker] section: what a job's refs and closes keys look like
	// and how they open.
	Tracker Tracker `toml:"tracker"`
	// Slots is the whole-project [slots] section: the numbered slots rotor hands its worktrees
	// (internal/slot). Zero hands out none.
	Slots Slots `toml:"slots"`
	// Director is the whole-project [director] section: a goal director's tick agent and pacing.
	Director Director `toml:"director"`
	// Review is the code review stage, [review]. Read it through the resolved view (Reviewers,
	// ReviewCommand, JudgeCommand), never its fields' raw values.
	Review Review `toml:"review"`
	// ReviewerConfigs are the project's [[reviewer]] entries as written. Read reviewers through
	// Reviewers.
	ReviewerConfigs []ReviewerConfig `toml:"reviewer"`
	// Ship is the repo's [ship] section: building and delivering the default branch's newest
	// commit after it moves (internal/ship). Per repo; off without build commands.
	Ship Ship `toml:"ship"`
	// Preview is the repo's [preview] section: building a merging job's head in its worktree
	// before it lands, delivering it and tearing it down (internal/ship). Per repo; off without
	// build commands.
	Preview Preview `toml:"preview"`

	// Root is the main checkout the config belongs to: git, worktrees and the repo's own files.
	Root string `toml:"-"`
	// Data is the project's data directory (home.Project of DataName), outside the repository:
	// its jobs under home.Jobs and rotor's state under home.State. "" when it can't be found.
	Data string `toml:"-"`
	// Path is the file the config was read from, or "" when defaults were used.
	Path string `toml:"-"`
	// Repo is the repository's name in its project: its [[repo]] name in project.toml, or, for a
	// project without one, the checkout's directory name. Read a job's repo with ForRepo.
	Repo string `toml:"-"`

	// project is the project the repo belongs to (LoadProject), nil for a config loaded alone.
	project *Project
}

// SessionPlaceholder, in a worker's or grader's command, is replaced by the agent's session id: a
// fresh UUID each launch (dispatch.ExpandSession). In mgmt's or the planner's resume command it is
// the recorded session to resume.
const SessionPlaceholder = "{session}"

// DefaultResume is mgmt's and the planner's resume command while their command is the default
// claude.
var DefaultResume = []string{"claude", "--resume", SessionPlaceholder}

// Agent configures an agent rotor starts in a core terminal.
type Agent struct {
	// Command is the program and its arguments, run as given (no shell). For a worker or grader,
	// SessionPlaceholder in any argument becomes a fresh UUID at each launch, recorded in the
	// agent's record and start event (e.g. "--session-id", "{session}" for claude).
	Command []string `toml:"command"`
	// Prompt optionally overrides the built-in prompt template (workers and graders), relative to
	// the main checkout. It applies only to jobs of the feature kind: other kinds (bug) always
	// use their built-in prompts.
	Prompt string `toml:"prompt"`
	// Resume, for mgmt and the planner only, is the command rotor init runs instead of Command to
	// resume the role's recorded session, SessionPlaceholder. It defaults to DefaultResume while
	// Command is the default; a role with its own Command and no Resume always starts fresh, as
	// does an empty Resume.
	Resume []string `toml:"resume"`
}

// Core terminal names are 1-32 of [a-z0-9-_.]. Worker names are <project>-NNNNN-NN, so the project
// name may use at most 32 - len("-NNNNN-NN") characters. It is also used in label values.
var projectRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,22}$`)

// Default returns the defaults for a project rooted at root.
func Default(root string) Config {
	cfg := Config{
		Project:           projectName(filepath.Base(root)),
		MaxWorkers:        3,
		AdhocWeight:       1,
		MaxAttempts:       3,
		MaxPRRounds:       3,
		RespondToReviews:  true,
		MaxReviewRounds:   2,
		StallAfter:        6 * time.Hour,
		UsageLimitBackoff: time.Hour,
		ThrottleBackoff:   5 * time.Minute,
		MergePolicy:       MergePR,
		LocalAccept:       AcceptHuman,
		WorktreeRoot:      "../{project}-wt",
		Worker:            Agent{Command: []string{"claude"}},
		Grader:            Agent{Command: []string{"claude"}},
		Mgmt:              Agent{Command: []string{"claude"}, Resume: slices.Clone(DefaultResume)},
		Planner:           Agent{Command: []string{"claude"}, Resume: slices.Clone(DefaultResume)},
		Review:            Review{Enabled: true, Isolate: true},
		Director:          Director{Quiet: DefaultDirectorQuiet, Gap: DefaultDirectorGap},
		Ship:              Ship{Timeout: DefaultShipTimeout, Keep: DefaultShipKeep},
		Preview:           Preview{Timeout: DefaultPreviewTimeout},
		Root:              root,
	}
	cfg.Data, _ = home.Project(cfg.DataName())
	return cfg
}

// DataName is the name the project's data directory is found by: $ROTOR_PROJECT when set, else
// the project.
func (c Config) DataName() string {
	if name := os.Getenv(home.ProjectEnv); name != "" {
		return name
	}
	return c.Project
}

// setData points Data at the project's data directory.
func (c *Config) setData() error {
	dir, err := home.Project(c.DataName())
	if err != nil {
		return err
	}
	c.Data = dir
	return nil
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

// Load reads root/rotor.toml over the defaults. A missing file yields the defaults. It loads the
// one repo alone: LoadProject finds the project the repo belongs to.
func Load(root string) (Config, error) {
	cfg, _, err := decode(root)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.validate(); err != nil {
		if cfg.Path == "" {
			return cfg, err
		}
		return Config{}, fmt.Errorf("%s: %w", cfg.Path, err)
	}
	if err := cfg.setData(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// decode reads root/rotor.toml over the defaults, unvalidated, and returns its metadata (empty
// when there is no file).
func decode(root string) (Config, toml.MetaData, error) {
	cfg := Default(root)
	cfg.Repo = projectName(filepath.Base(root))
	path := filepath.Join(root, FileName)
	md, err := toml.DecodeFile(path, &cfg)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return cfg, toml.MetaData{}, nil
	case err != nil:
		return Config{}, md, fileError(path, err)
	}
	cfg.Path = path
	roleResume(md, &cfg.Mgmt, &cfg.Planner)
	if err := undecoded(path, md); err != nil {
		return Config{}, md, err
	}
	return cfg, md, nil
}

// fileError names path in a decode error, with the line and column of a syntax error.
func fileError(path string, err error) error {
	if perr, ok := errors.AsType[toml.ParseError](err); ok {
		return fmt.Errorf("%s:%d:%d: %s", path, perr.Position.Line, perr.Position.Col, perr.Message)
	}
	return fmt.Errorf("%s: %w", path, err)
}

// roleResume applies mgmt's and the planner's command and resume defaults: a role's own command
// has no default resume (it may not be claude), and the planner follows mgmt unless it has its
// own command.
func roleResume(md toml.MetaData, mgmt, planner *Agent) {
	if md.IsDefined("mgmt", "command") && !md.IsDefined("mgmt", "resume") {
		mgmt.Resume = nil
	}
	switch {
	case !md.IsDefined("planner", "command"):
		planner.Command = mgmt.Command
		if !md.IsDefined("planner", "resume") {
			planner.Resume = mgmt.Resume
		}
	case !md.IsDefined("planner", "resume"):
		planner.Resume = nil
	}
}

// undecoded refuses keys rotor doesn't know.
func undecoded(path string, md toml.MetaData) error {
	undecoded := md.Undecoded()
	if len(undecoded) == 0 {
		return nil
	}
	keys := make([]string, len(undecoded))
	for i, k := range undecoded {
		keys[i] = k.String()
	}
	msg := fmt.Sprintf("%s: unknown keys: %s", path, strings.Join(keys, ", "))
	if slices.ContainsFunc(keys, func(k string) bool {
		return strings.HasSuffix(k, ".kind") || strings.HasSuffix(k, ".args") || k == "mgmt.agent"
	}) {
		msg += ` (agents now take command = ["program", "arg", ...]; mgmt is found by its label)`
	}
	return errors.New(msg)
}

func (c Config) validate() error {
	return errors.Join(c.validateRepo(), c.validateProject())
}

// validateProject checks the whole-project settings (ProjectKeys): in a project with a
// project.toml they come from it.
func (c Config) validateProject() error {
	var errs []error
	if !projectRe.MatchString(c.Project) {
		errs = append(errs, fmt.Errorf("project %q: must match %s", c.Project, projectRe))
	}
	if name := os.Getenv(home.ProjectEnv); name != "" && !projectRe.MatchString(name) {
		errs = append(errs, fmt.Errorf("$%s %q: must match %s", home.ProjectEnv, name, projectRe))
	}
	if c.MaxWorkers < 1 {
		errs = append(errs, fmt.Errorf("max_workers %d: must be at least 1", c.MaxWorkers))
	}
	if c.AdhocWeight < 0 {
		errs = append(errs, fmt.Errorf("adhoc_weight %d: must not be negative", c.AdhocWeight))
	}
	if c.StallAfter <= 0 {
		errs = append(errs, fmt.Errorf("stall_after %s: must be positive", c.StallAfter))
	}
	if c.UsageLimitBackoff <= 0 {
		errs = append(errs, fmt.Errorf("usage_limit_backoff %s: must be positive", c.UsageLimitBackoff))
	}
	if c.ThrottleBackoff <= 0 {
		errs = append(errs, fmt.Errorf("throttle_backoff %s: must be positive", c.ThrottleBackoff))
	}
	errs = append(errs, validateAgents(map[string]Agent{"mgmt": c.Mgmt, "planner": c.Planner}, "mgmt", "planner")...)
	errs = append(errs, c.Tracker.validate()...)
	errs = append(errs, c.Slots.validate()...)
	errs = append(errs, c.Director.validate()...)
	return errors.Join(errs...)
}

// validateRepo checks the per-repo settings: everything but ProjectKeys.
func (c Config) validateRepo() error {
	var errs []error
	if c.MaxAttempts < 1 {
		errs = append(errs, fmt.Errorf("max_attempts %d: must be at least 1", c.MaxAttempts))
	}
	if c.MaxPRRounds < 1 {
		errs = append(errs, fmt.Errorf("max_pr_rounds %d: must be at least 1", c.MaxPRRounds))
	}
	if c.MaxReviewRounds < 1 {
		errs = append(errs, fmt.Errorf("max_review_rounds %d: must be at least 1", c.MaxReviewRounds))
	}
	errs = append(errs, c.validateReview()...)
	if !slices.Contains([]string{MergeAuto, MergePR, MergeLocal}, c.MergePolicy) {
		errs = append(errs, fmt.Errorf("merge_policy %q: must be auto, pr or local", c.MergePolicy))
	}
	errs = append(errs, c.validateLocalAccept()...)
	if c.WorktreeRoot == "" {
		errs = append(errs, errors.New("worktree_root: must not be empty"))
	}
	for _, g := range c.SharedTouches {
		if err := touches.Valid(g); err != nil {
			errs = append(errs, fmt.Errorf("shared_touches %q: %w", g, err))
		}
	}
	errs = append(errs, validateAgents(map[string]Agent{"worker": c.Worker, "grader": c.Grader}, "worker", "grader")...)
	errs = append(errs, c.Ship.validate()...)
	errs = append(errs, c.Preview.validate()...)
	return errors.Join(errs...)
}

// AutoAccept reports whether the merge watcher lands this repo's merging jobs itself:
// local_accept auto under merge_policy local with local_push (validation allows auto only so).
func (c Config) AutoAccept() bool {
	return c.LocalAccept == AcceptAuto && c.MergePolicy == MergeLocal && c.LocalPush
}

// validateLocalAccept checks local_accept: human or auto, and auto only with merge_policy local
// and local_push, since without a push there is nothing for rotor to land on its own.
func (c Config) validateLocalAccept() []error {
	switch c.LocalAccept {
	case AcceptHuman:
		return nil
	case AcceptAuto:
	default:
		return []error{fmt.Errorf("local_accept %q: must be human or auto", c.LocalAccept)}
	}
	var errs []error
	if c.MergePolicy != MergeLocal {
		errs = append(errs, fmt.Errorf("local_accept auto: needs merge_policy = %q, not %q (set it, or local_accept = %q)", MergeLocal, c.MergePolicy, AcceptHuman))
	}
	if !c.LocalPush {
		errs = append(errs, fmt.Errorf("local_accept auto: needs local_push = true (set it, or local_accept = %q)", AcceptHuman))
	}
	return errs
}

// validateAgents checks the agents named in order.
func validateAgents(agents map[string]Agent, order ...string) []error {
	var errs []error
	for _, name := range order {
		a := agents[name]
		if len(a.Command) == 0 || a.Command[0] == "" {
			errs = append(errs, fmt.Errorf("%s.command: must name a program", name))
		}
		switch {
		case len(a.Resume) == 0:
		case name == "worker" || name == "grader":
			errs = append(errs, fmt.Errorf("%s.resume: only mgmt and the planner resume a session", name))
		case a.Resume[0] == "":
			errs = append(errs, fmt.Errorf("%s.resume: must name a program", name))
		case !slices.ContainsFunc(a.Resume, func(s string) bool { return strings.Contains(s, SessionPlaceholder) }):
			errs = append(errs, fmt.Errorf("%s.resume: must contain %s, the session to resume", name, SessionPlaceholder))
		}
	}
	return errs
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
