package doctor

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
)

// CheckReview is the code review check `rotor doctor` reports: off when [review] is disabled;
// otherwise whether every enabled reviewer's command and the judge's will run (each argv checked
// as a command, as CheckSetup checks setup's), listing the reviewers as blocking or advisory, with
// their when globs. Review
// on with every reviewer disabled warns: jobs go straight to merging.
func CheckReview(ctx context.Context, root string, cfg config.Config, lookPath func(string) (string, error), recipes RecipeLister) Result {
	const name = "review"
	if !cfg.Review.Enabled {
		return Result{Name: name, Level: Pass, Detail: "off ([review] enabled = false)"}
	}
	reviewers := cfg.Reviewers()
	if len(reviewers) == 0 {
		return Result{Name: name, Level: Warn, Detail: "on with no reviewer enabled: jobs skip review",
			Fix: "enable a reviewer, or set [review] enabled = false in " + config.FileName}
	}
	var cmds, listed []string
	add := func(argv []string) {
		if c := strings.Join(argv, " "); !slices.Contains(cmds, c) {
			cmds = append(cmds, c)
		}
	}
	for _, r := range reviewers {
		add(r.Command)
		mode := "advisory"
		if r.Blocking {
			mode = "blocking"
		}
		if len(r.When) > 0 {
			mode += ", when " + strings.Join(r.When, " ")
		}
		listed = append(listed, fmt.Sprintf("%s (%s)", r.Name, mode))
	}
	add(cfg.JudgeCommand())
	r := checkCommands(ctx, name, root, cmds, lookPath, recipes)
	if r.Level != Pass {
		r.Fix = "install what is missing, or change [review].command, [review.judge].command or a [[reviewer]] command in " + config.FileName
		return r
	}
	r.Detail = "reviewers " + strings.Join(listed, ", ") + "; judge " + strings.Join(cfg.JudgeCommand(), " ")
	return r
}

// CheckJudgeIndependence compares the worker's and code review's judge's commands as
// CheckGraderIndependence compares the grader's: the same agent and model is a Warn, never a Fail.
func CheckJudgeIndependence(worker, judge []string) Result {
	return independence("judge", "[review.judge].command", worker, judge)
}
