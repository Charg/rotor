package doctor

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/goal"
)

// GoalSharesFix is how to give a goal whose share rounds to 0 a worker of its own.
const GoalSharesFix = "raise max_workers or the goal's weight, or lower the other goals' weights or adhoc_weight"

// CheckGoalShares is the goal shares check for cfg's project: how max_workers splits between the
// running goals (goal.Status.Shared) and ad-hoc jobs (goal.Shares), with a warning for each goal
// whose share rounds to 0, which runs only on borrowed slots. Without a running goal it passes
// saying so.
func CheckGoalShares(cfg config.Config) Result {
	r := Result{Name: "goal shares"}
	goals, _, err := goal.List(cfg.Data)
	if err != nil {
		r.Level, r.Detail = Warn, "can't read the goals: "+err.Error()
		return r
	}
	weight := goal.Weights(goals, cfg.AdhocWeight)
	if weight == nil {
		r.Detail = "no running goals"
		return r
	}
	shares := goal.Shares(cfg.MaxWorkers, weight)
	names := make([]string, 0, len(shares))
	for name := range shares {
		names = append(names, name)
	}
	slices.Sort(names) // goal.AdHoc ("") first
	var parts, zero []string
	for _, name := range names {
		label := "ad-hoc jobs"
		if name != goal.AdHoc {
			label = name
			if shares[name] == 0 {
				zero = append(zero, name)
			}
		}
		parts = append(parts, fmt.Sprintf("%s %d (weight %d)", label, shares[name], weight[name]))
	}
	r.Detail = fmt.Sprintf("%d workers: %s", cfg.MaxWorkers, strings.Join(parts, ", "))
	if len(zero) > 0 {
		r.Level, r.Fix = Warn, GoalSharesFix
		r.Detail += fmt.Sprintf("; share 0, runs only on borrowed slots: %s", strings.Join(zero, ", "))
	}
	return r
}
