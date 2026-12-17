package dispatch_test

import "github.com/Charg/rotor/internal/dispatch"

// promptCases are job worker prompts pinned by goldens: testdata holds each one as
// feature-prompt-<name>.golden (TestWorkerPromptGoldens).
func promptCases() map[string]dispatch.JobPromptData {
	base := func() dispatch.JobPromptData {
		return dispatch.JobPromptData{
			ID: "00001", Title: "Dispatch", SpecPath: "/r/jobs/f-00001/spec.md", Branch: "rotor/00001-f",
			Worktree: "/wt/00001", Root: "/r", Result: "/r/state/results/00001.md", Verify: []string{"just lint", "just test"},
			Project: "proj", Tickets: []dispatch.PromptTicket{
				{ID: "00001/02", Title: "Wire up", Path: "/r/jobs/f-00001/issues/02-w.md"},
				{ID: "00001/03", Title: "Ship", Path: "/r/jobs/f-00001/issues/03-s.md"},
			},
		}
	}
	todo := base()
	redispatch := base()
	redispatch.Redispatch = true
	redispatch.Done = []dispatch.PromptTicket{{ID: "00001/01", Title: "Start", Path: "/r/jobs/f-00001/issues/01-s.md"}}
	allDone := base()
	allDone.Kind = "feature"
	allDone.Done, allDone.Tickets = allDone.Tickets, nil
	noVerify := base()
	noVerify.Verify = nil
	mergesAfter := base()
	mergesAfter.Repo = "live"
	mergesAfter.MergesAfter = []dispatch.PromptDependency{
		{ID: "00012", Title: "Terraform module", Status: "merging", Repo: "modules", Branch: "rotor/00012-module", PR: "https://github.com/o/modules/pull/4"},
		{ID: "00013", Title: "IAM roles", Status: "in-progress", Repo: "modules", Branch: "rotor/00013-iam"},
	}
	retry := base()
	retry.Done = []dispatch.PromptTicket{{ID: "00001/01", Title: "Start", Path: "/r/jobs/f-00001/issues/01-s.md"}}
	retry.Retry = &dispatch.PromptRetry{
		Stage: "review", Detail: "changes requested after 2 review rounds sent back (max_review_rounds 2): see the report",
		Comments: "Use flock, not a pid file.", Report: "/r/state/reports/00001.json",
	}
	retryBare := base()
	retryBare.Retry = &dispatch.PromptRetry{Stage: "grading", Detail: "needs revision after 3 attempts (max_attempts 3): TestLock fails"}
	interrupted := base()
	interrupted.Done = retry.Done
	interrupted.Retry = &dispatch.PromptRetry{Interrupted: true}
	return map[string]dispatch.JobPromptData{"interrupted": interrupted, "todo": todo, "redispatch": redispatch, "all-done": allDone, "no-verify": noVerify,
		"merges-after": mergesAfter, "retry": retry, "retry-grading": retryBare}
}

// spikeCase is a spike's worker prompt: no tickets, and a prototypes path.
func spikeCase() dispatch.JobPromptData {
	data := promptCases()["todo"]
	data.Kind, data.ID, data.Tickets = "spike", "00042", nil
	data.Prototypes = "/r/jobs/f-00042/prototypes"
	return data
}
