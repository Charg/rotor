package dispatch_test

import "github.com/Charg/rotor/internal/dispatch"

// promptCases are feature worker prompts whose rendering must not change: testdata holds each one
// as rendered by the single-file template the frame and kind sections replaced.
func promptCases() map[string]dispatch.FeaturePromptData {
	base := func() dispatch.FeaturePromptData {
		return dispatch.FeaturePromptData{
			ID: "00001", Title: "Dispatch", SpecPath: "/r/.scratch/f-00001/spec.md", Branch: "rotor/00001-f",
			Worktree: "/wt/00001", Root: "/r", Result: "/r/.rotor/results/00001.md", Verify: []string{"just lint", "just test"},
			Project: "proj", Tickets: []dispatch.PromptTicket{
				{ID: "00001/02", Title: "Wire up", Path: "/r/.scratch/f-00001/issues/02-w.md"},
				{ID: "00001/03", Title: "Ship", Path: "/r/.scratch/f-00001/issues/03-s.md"},
			},
		}
	}
	todo := base()
	redispatch := base()
	redispatch.Redispatch = true
	redispatch.Done = []dispatch.PromptTicket{{ID: "00001/01", Title: "Start", Path: "/r/.scratch/f-00001/issues/01-s.md"}}
	allDone := base()
	allDone.Kind = "feature"
	allDone.Done, allDone.Tickets = allDone.Tickets, nil
	noVerify := base()
	noVerify.Verify = nil
	return map[string]dispatch.FeaturePromptData{"todo": todo, "redispatch": redispatch, "all-done": allDone, "no-verify": noVerify}
}
