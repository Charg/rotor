package dispatch_test

import "github.com/Charg/rotor/internal/dispatch"

// promptCases are job worker prompts pinned by goldens: testdata holds each one as
// feature-prompt-<name>.golden (TestWorkerPromptGoldens).
func promptCases() map[string]dispatch.JobPromptData {
	base := func() dispatch.JobPromptData {
		return dispatch.JobPromptData{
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
	return map[string]dispatch.JobPromptData{"todo": todo, "redispatch": redispatch, "all-done": allDone, "no-verify": noVerify}
}

// spikeCase is a spike's worker prompt: no tickets, and a prototypes path.
func spikeCase() dispatch.JobPromptData {
	data := promptCases()["todo"]
	data.Kind, data.ID, data.Tickets = "spike", "00042", nil
	data.Prototypes = "/r/.scratch/f-00042/prototypes"
	return data
}
