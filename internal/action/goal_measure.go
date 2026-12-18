package action

import (
	"context"
	"io"

	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/goal"
)

// MeasureGoal starts goal slug's measure in its measurer terminal (`rotor goal measure`,
// director.Measurer.Start): at the measure repo's default branch's head, never while one runs.
func MeasureGoal(ctx context.Context, m director.Measurer, slug string) (director.Record, error) {
	return m.Start(ctx, slug)
}

// RunGoalMeasure is the measurer terminal's own work (`rotor goal measure --run`,
// director.Measurer.Run): it measures goal slug, copying the output to w, and appends the point to
// its measure history.
func RunGoalMeasure(ctx context.Context, m director.Measurer, slug string, w io.Writer) (goal.Point, error) {
	return m.Run(ctx, slug, w)
}
