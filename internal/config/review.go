package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/Charg/rotor/internal/touches"
)

// Review is [review]: the code review stage a satisfied grade moves a reviewed kind's job to
// (job.Playbook.Reviewed), where reviewers judge the whole change and a judge writes the report.
type Review struct {
	// Enabled turns the stage on (the default). Off, satisfied jobs go straight to merging.
	Enabled bool `toml:"enabled"`
	// Command is every reviewer's and the judge's command unless they set their own; empty means
	// [grader].command. Read it through ReviewCommand.
	Command []string `toml:"command"`
	// Isolate gives each reviewer and the judge a worktree of its own (the default); off, they
	// share one review worktree.
	Isolate bool `toml:"isolate"`
	// Judge is [review.judge].
	Judge JudgeConfig `toml:"judge"`
}

// JudgeConfig is [review.judge].
type JudgeConfig struct {
	// Command is the judge's command; empty means ReviewCommand. Read it through JudgeCommand.
	Command []string `toml:"command"`
}

// ReviewerConfig is one [[reviewer]] as written in rotor.toml. Read reviewers through Reviewers.
type ReviewerConfig struct {
	Name string `toml:"name"`
	// Prompt is a markdown file, relative to rotor.toml, holding the reviewer's focus.
	Prompt string `toml:"prompt"`
	// Checks are the reviewer's focus as a list, instead of Prompt.
	Checks []string `toml:"checks"`
	// Blocking, false, caps the reviewer's findings at advisory. Default true.
	Blocking *bool `toml:"blocking"`
	// Enabled, false, turns the reviewer off. Default true.
	Enabled *bool `toml:"enabled"`
	// Command is the reviewer's own command; empty means ReviewCommand.
	Command []string `toml:"command"`
	// When are touches globs: when set, the reviewer runs in a round only when the job's diff
	// against its base changes a file one of them matches (Reviewer.Applies).
	When []string `toml:"when"`
}

// Reviewer is one enabled reviewer, resolved (Reviewers).
type Reviewer struct {
	Name string
	// Default marks one of rotor's default reviewers (DefaultReviewers): with no Prompt and no
	// Checks, its focus is the prompt rotor embeds under its name (internal/review).
	Default bool
	// Prompt is the absolute path of the markdown file holding the reviewer's focus, "" if none.
	Prompt string
	// Checks are the reviewer's focus as a list, if it has them.
	Checks []string
	// Blocking says the reviewer's findings may block the change; false caps them at advisory.
	Blocking bool
	// Command is the reviewer's command, every fallback applied.
	Command []string
	// When are the touches globs of the files the reviewer runs for, none for every change. Whether
	// it runs in a round is Applies.
	When []string
}

// Applies reports whether r reviews a change of the files changed: always with no When, or when
// changed is nil (the files aren't known), else when one of When matches one of them.
func (r Reviewer) Applies(changed []string) bool {
	if len(r.When) == 0 || changed == nil {
		return true
	}
	return slices.ContainsFunc(changed, func(f string) bool {
		return slices.ContainsFunc(r.When, func(g string) bool { return touches.Match(g, f) })
	})
}

// JudgeName is the name reserved for the judge: no reviewer may take it.
const JudgeName = "judge"

// LandingName is the name reserved for an auto-accept's landing worktree
// (dispatch.LandingWorktree, <project>-<NNNNN>-review-landing): no reviewer may take it.
const LandingName = "landing"

// DefaultReviewer is one of the reviewers rotor ships.
type DefaultReviewer struct {
	Name     string
	Blocking bool
}

// DefaultReviewers are the reviewers rotor ships, in the order they run and report.
var DefaultReviewers = []DefaultReviewer{
	{Name: "correctness", Blocking: true},
	{Name: "security", Blocking: true},
	{Name: "tests", Blocking: true},
	{Name: "design", Blocking: true},
	{Name: "performance", Blocking: false},
}

// reviewerNameRe is a reviewer's name: it goes into file names, worktree names and labels.
var reviewerNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

func isDefaultReviewer(name string) bool {
	return slices.ContainsFunc(DefaultReviewers, func(d DefaultReviewer) bool { return d.Name == name })
}

// ReviewCommand is every reviewer's and the judge's command unless they set their own: [review]
// command, else [grader].command.
func (c Config) ReviewCommand() []string {
	if len(c.Review.Command) > 0 {
		return c.Review.Command
	}
	return c.Grader.Command
}

// JudgeCommand is the judge's command: [review.judge] command, else ReviewCommand.
func (c Config) JudgeCommand() []string {
	if len(c.Review.Judge.Command) > 0 {
		return c.Review.Judge.Command
	}
	return c.ReviewCommand()
}

// Reviewers are the enabled reviewers, in a stable order: rotor's defaults (DefaultReviewers),
// each replaced by the project's [[reviewer]] of the same name, then the project's own in the
// order rotor.toml lists them. Every command is resolved. It is the only view of the review
// settings the rest of rotor reads.
func (c Config) Reviewers() []Reviewer {
	byName := map[string]ReviewerConfig{}
	for _, r := range c.ReviewerConfigs {
		byName[r.Name] = r
	}
	var out []Reviewer
	add := func(r Reviewer, rc ReviewerConfig, ok bool) {
		if ok {
			if rc.Enabled != nil && !*rc.Enabled {
				return
			}
			if rc.Prompt != "" || len(rc.Checks) > 0 {
				r.Prompt, r.Checks = c.reviewerPrompt(rc.Prompt), rc.Checks
			}
			if rc.Blocking != nil {
				r.Blocking = *rc.Blocking
			}
			if len(rc.Command) > 0 {
				r.Command = rc.Command
			}
			r.When = rc.When
		}
		if len(r.Command) == 0 {
			r.Command = c.ReviewCommand()
		}
		out = append(out, r)
	}
	for _, d := range DefaultReviewers {
		rc, ok := byName[d.Name]
		add(Reviewer{Name: d.Name, Default: true, Blocking: d.Blocking}, rc, ok)
	}
	for _, rc := range c.ReviewerConfigs {
		if !isDefaultReviewer(rc.Name) {
			add(Reviewer{Name: rc.Name, Blocking: true}, rc, true)
		}
	}
	return out
}

// reviewerPrompt is the absolute path of a reviewer's prompt file p, relative to rotor.toml (the
// main checkout); "" stays "".
func (c Config) reviewerPrompt(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.Root, p)
}

// validateReview checks the review settings: commands that name a program, and reviewers with a
// valid, unique name other than the judge's, and exactly one of prompt (an existing file) or
// checks, and valid when globs. A reviewer named after a default may have neither prompt nor
// checks: it keeps the default's focus.
func (c Config) validateReview() []error {
	var errs []error
	for _, a := range []struct {
		name string
		cmd  []string
	}{{"review.command", c.Review.Command}, {"review.judge.command", c.Review.Judge.Command}} {
		if len(a.cmd) > 0 && a.cmd[0] == "" {
			errs = append(errs, fmt.Errorf("%s: must name a program", a.name))
		}
	}
	seen := map[string]bool{}
	for i, r := range c.ReviewerConfigs {
		name := fmt.Sprintf("reviewer %q", r.Name)
		switch {
		case r.Name == "":
			errs = append(errs, fmt.Errorf("reviewer %d: must have a name", i+1))
			continue
		case r.Name == JudgeName:
			errs = append(errs, fmt.Errorf("%s: the name is reserved for the judge", name))
		case r.Name == LandingName:
			errs = append(errs, fmt.Errorf("%s: the name is reserved for the landing worktree of local_accept auto", name))
		case !reviewerNameRe.MatchString(r.Name):
			errs = append(errs, fmt.Errorf("%s: name must match %s", name, reviewerNameRe))
		}
		if seen[r.Name] {
			errs = append(errs, fmt.Errorf("%s: defined twice", name))
		}
		seen[r.Name] = true
		switch {
		case r.Prompt != "" && len(r.Checks) > 0:
			errs = append(errs, fmt.Errorf("%s: has both prompt and checks; give one", name))
		case r.Prompt == "" && len(r.Checks) == 0 && !isDefaultReviewer(r.Name):
			errs = append(errs, fmt.Errorf("%s: needs prompt (a file) or checks (a list)", name))
		case r.Prompt != "":
			if _, err := os.Stat(c.reviewerPrompt(r.Prompt)); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					err = errors.New("no such file")
				}
				errs = append(errs, fmt.Errorf("%s: prompt %s: %v", name, r.Prompt, err))
			}
		}
		if len(r.Command) > 0 && r.Command[0] == "" {
			errs = append(errs, fmt.Errorf("%s: command must name a program", name))
		}
		for _, g := range r.When {
			if err := touches.Valid(g); err != nil {
				errs = append(errs, fmt.Errorf("%s: when %q: %w", name, g, err))
			}
		}
	}
	return errs
}
