package review

import (
	"context"

	"github.com/Charg/rotor/internal/job"
)

// keep carries job f's last approval over to round, when nothing but clean merges of the base
// changed since: see ticket 06. It reports whether it did.
func (s *Stage) keep(_ context.Context, _ *job.Job, _ int, _ string) (string, bool, error) {
	return "", false, nil
}
