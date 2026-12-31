package review

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/ticket"
)

// keep carries job f's last approval over to round, reviewing sha, with no agents: when the last
// report was approved at a commit X and every commit since on the branch's first-parent line is a
// merge of the base with nothing resolved by hand (grade.WorkerChanges, as a regrade keeps a
// ticket). It then writes the round's report (Report.Kept naming X, X's findings carried over)
// and moves the job to merging, reporting true. Anything else is a full review. An approval given
// under another review config (Report.Config) is one too, as is one whose reviewers aren't those that
// apply to sha's diff (reviewers): the returned note then says so.
func (s *Stage) keep(ctx context.Context, f *job.Job, round int, sha string, reviewers []config.Reviewer) (string, bool, error) {
	data := s.data()
	last, ok, err := LoadReport(data, f.Serial)
	if err != nil || !ok || last.Verdict != Approved || last.SHA == "" || last.Round >= round {
		return "", false, err
	}
	if ok, err := s.onlyBaseMerges(ctx, last.SHA, sha); err != nil || !ok {
		return "", false, err
	}
	current, err := currentConfig(s.cfg(), reviewers)
	if err != nil {
		return "", false, err
	}
	// A report from before fingerprints has none and matches, so upgrading rotor reviews nothing again.
	if last.Config != "" && last.Config != current {
		return "approval not kept: review config changed", false, nil
	}
	kept := last
	kept.SHA, kept.Round, kept.Kept, kept.Problem, kept.Config = sha, round, last.SHA, "", current
	if err := writeJSON(RoundPath(data, f.Serial, Judge, round), kept); err != nil {
		return "", false, err
	}
	if err := writeJSON(ReportPath(data, f.Serial), kept); err != nil {
		return "", false, err
	}
	return "", true, s.finish(ctx, f, ticket.Merging, "approval kept from "+last.SHA)
}

// onlyBaseMerges reports whether from..to holds nothing of the worker's: from is an ancestor of
// to, no commit on to's first-parent line since is the branch's own, each merge on it merges only
// commits already in the base, and none has a file resolved by hand.
func (s *Stage) onlyBaseMerges(ctx context.Context, from, to string) (bool, error) {
	root := s.root()
	if _, err := s.D.Git.Run(ctx, root, "merge-base", "--is-ancestor", from, to); err != nil {
		// Not an ancestor (a force-push), or gone: review again.
		return false, nil
	}
	rng := from + ".." + to
	own, err := s.D.Git.Run(ctx, root, "rev-list", "--first-parent", "--no-merges", rng, "--")
	if err != nil {
		return false, fmt.Errorf("list the branch's commits since %s: %w", from, err)
	}
	if strings.TrimSpace(own) != "" {
		return false, nil
	}
	merges, err := s.D.Git.Run(ctx, root, "rev-list", "--first-parent", "--merges", "--parents", rng, "--")
	if err != nil {
		return false, fmt.Errorf("list the merges since %s: %w", from, err)
	}
	bases, err := s.baseRefs(ctx)
	if err != nil {
		return false, err
	}
	for line := range strings.Lines(merges) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		for _, parent := range fields[2:] {
			if !s.inAny(ctx, parent, bases) {
				return false, nil
			}
		}
	}
	changed, err := grade.WorkerChanges(ctx, s.D.Git, root, from, to)
	if err != nil {
		return false, err
	}
	return len(changed) == 0, nil
}

// changed returns the files of the job's diff against its base at sha, asked of git at most once
// and only when called; nil when git can't tell, which every reviewer applies to
// (config.Reviewer.Applies).
func (s *Stage) changed(ctx context.Context, sha string) func() []string {
	return sync.OnceValue(func() []string {
		bases, err := s.baseRefs(ctx)
		if err != nil {
			return nil
		}
		for _, base := range bases {
			if files, err := s.D.Git.DiffFiles(ctx, s.root(), base, sha); err == nil {
				return append([]string{}, files...) // an empty diff is known, not nil
			}
		}
		return nil
	})
}

// applies reports whether reviewer r applies to the files changed gives, which is only asked for a
// reviewer with when globs.
func applies(r config.Reviewer, changed func() []string) bool {
	return len(r.When) == 0 || r.Applies(changed())
}

// applying are the reviewers that apply to the files changed gives, in order.
func applying(reviewers []config.Reviewer, changed func() []string) []config.Reviewer {
	var out []config.Reviewer
	for _, r := range reviewers {
		if applies(r, changed) {
			out = append(out, r)
		}
	}
	return out
}

// baseRefs are the refs the base can be found at: origin's copy, then the local branch.
func (s *Stage) baseRefs(ctx context.Context) ([]string, error) {
	base, err := s.base(ctx)
	if err != nil {
		return nil, err
	}
	return []string{"origin/" + base, base}, nil
}

// inAny reports whether commit is an ancestor of (or is) one of refs.
func (s *Stage) inAny(ctx context.Context, commit string, refs []string) bool {
	for _, ref := range refs {
		if _, err := s.D.Git.Run(ctx, s.root(), "merge-base", "--is-ancestor", commit, ref); err == nil {
			return true
		}
	}
	return false
}
