package job

import (
	"fmt"

	"github.com/Charg/rotor/internal/goal"
)

// CheckGoal refuses a job whose goal field names no goal: no goals/<slug>/goal.md under the
// project's data directory data. A job with no goal passes.
func CheckGoal(data string, f *Job) error {
	if f.Goal == "" {
		return nil
	}
	if err := goal.CheckSlug(f.Goal); err != nil {
		return fmt.Errorf("job %s: goal: %w", f.ID(), err)
	}
	if !goal.Exists(data, f.Goal) {
		return fmt.Errorf("job %s names goal %q, which doesn't exist (no %s): create it with `rotor goal new %s` or fix the job's goal field before readying",
			f.ID(), f.Goal, goal.Path(data, f.Goal), f.Goal)
	}
	return nil
}
