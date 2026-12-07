package grade_test

import (
	"fmt"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// A satisfied feature, bug or chore moves to review while [review] is enabled, and to merging
// with it off; a satisfied spike goes to done either way.
func TestSatisfiedMovesToReview(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		reviewed := ticket.Merging
		if enabled {
			reviewed = ticket.Review
		}
		for kind, tc := range map[string]struct {
			project func(t *testing.T) *fproject
			satisfy func(t *testing.T, p *fproject)
			want    ticket.Status
		}{
			"feature": {
				project: func(t *testing.T) *fproject { return newJobProject(t, 3) },
				satisfy: func(t *testing.T, p *fproject) {
					for n := 1; n <= 3; n++ {
						p.answer(t, n, satisfied)
					}
				},
				want: reviewed,
			},
			"bug": {
				project: func(t *testing.T) *fproject { return newBugProject(t, 3, false) },
				satisfy: func(t *testing.T, p *fproject) { p.unitAnswer(t, satisfied) },
				want:    reviewed,
			},
			"chore": {
				project: newChoreProject,
				satisfy: func(t *testing.T, p *fproject) {
					gs := p.unitGraders(t)
					testutil.WriteFile(t, p.root, ".rotor/verdicts/00002.json", verifyPassed)
					if err := p.core.Finish(gs[0].Address, 0); err != nil {
						t.Fatal(err)
					}
				},
				want: reviewed,
			},
			"spike": {
				project: func(t *testing.T) *fproject { return newSpikeProject(t, 3) },
				satisfy: func(t *testing.T, p *fproject) { p.unitAnswer(t, satisfied) },
				want:    ticket.Done,
			},
		} {
			t.Run(fmt.Sprintf("%s/review=%v", kind, enabled), func(t *testing.T) {
				p := tc.project(t)
				p.cfg.Review.Enabled = enabled
				p.step(t)
				tc.satisfy(t, p)
				p.step(t)
				if got := p.job(t).Status; got != tc.want {
					t.Errorf("status = %s, want %s", got, tc.want)
				}
			})
		}
	}
}
