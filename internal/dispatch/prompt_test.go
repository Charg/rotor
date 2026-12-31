package dispatch_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
)

func TestRenderJobPrompt(t *testing.T) {
	data := dispatch.JobPromptData{
		ID: "00001", Title: "Dispatch", SpecPath: "/r/jobs/f-00001/spec.md", Branch: "rotor/00001-f",
		Worktree: "/wt/00001", Root: "/r", Result: "/r/state/results/00001.md", Verify: []string{"just lint", "just test"},
		Project: "proj", Tickets: []dispatch.PromptTicket{{ID: "00001/02", Title: "Wire up", Path: "/r/jobs/f-00001/issues/02-w.md"}},
	}
	got, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"job 00001: Dispatch", data.SpecPath, data.Branch, data.Worktree, data.Result,
		"- 00001/02 Wire up: " + data.Tickets[0].Path, "`just lint`; `just test`;", "rotor job submit", "rotor job ask", `rotor concern "<title>"`,
		"rotor owns the PR", "Don't open, comment on, merge or close the PR yourself, and don't push",
		"rotor sends you a message starting `rotor:`", "Treat it as a new round", "passed to the next worker",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}

	root := t.TempDir()
	testutil.WriteFile(t, root, "state/worker-prompt.md", "work on {{.ID}} in {{.Worktree}}\n")
	got, err = dispatch.RenderJobPrompt(root, "state/worker-prompt.md", data)
	if err != nil || got != "work on 00001 in /wt/00001" {
		t.Errorf("override = %q, %v", got, err)
	}

	testutil.WriteFile(t, root, "bad.md", "{{.Nope}}")
	if _, err := dispatch.RenderJobPrompt(root, "bad.md", data); err == nil {
		t.Error("unknown field: want error")
	}
	if _, err := dispatch.RenderJobPrompt(root, "missing.md", data); err == nil || !strings.Contains(err.Error(), "worker prompt") {
		t.Errorf("missing override: err = %v", err)
	}
}

var update = flag.Bool("update", false, "rewrite golden files")

// TestWorkerPromptGoldens pins the feature, bug and spike worker prompts to testdata. Regenerate with
// go test ./internal/dispatch -update.
func TestWorkerPromptGoldens(t *testing.T) {
	cases := map[string]dispatch.JobPromptData{}
	for name, data := range promptCases() {
		cases["feature-prompt-"+name] = data
	}
	bug := promptCases()["todo"]
	bug.Kind = "bug"
	cases["bug-prompt-todo"] = bug
	bug.ID, bug.Tickets = "00042", nil
	cases["bug-prompt-ticketless"] = bug
	cases["spike-prompt"] = spikeCase()
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", name+".golden")
			if *update {
				if err := os.WriteFile(path, []byte(got+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run go test -update)", err)
			}
			if got+"\n" != string(want) {
				t.Errorf("prompt changed (run go test -update if intended):\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// agentInstructionsStep is the worker prompt's step on recording conventions.
const agentInstructionsStep = "4. If the work creates or changes a convention future agents must follow (an interface to go through, a rule, a command), update the repo's agent instructions (`AGENTS.md`, or whichever file the repo uses), or wherever they say conventions go, in the commit that introduces it. One-off discoveries don't go there: put them in the result's notes for future agents."

// TestWorkerPromptAgentInstructions checks that workers whose commits merge are told to record the
// conventions their work creates in the agent instructions, and a spike's worker isn't.
func TestWorkerPromptAgentInstructions(t *testing.T) {
	for kind, want := range map[string]bool{"": true, "feature": true, "bug": true, "chore": true, "spike": false} {
		for name, data := range map[string]dispatch.JobPromptData{"tickets": promptCases()["todo"], "ticketless": {}} {
			if name == "ticketless" {
				data = promptCases()["todo"]
				data.Tickets = nil
			}
			data.Kind = kind
			got, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(got, agentInstructionsStep) != want {
				t.Errorf("kind %q %s: has the agent-instructions step = %v, want %v:\n%s", kind, name, !want, want, got)
			}
			if want && !strings.Contains(got, "notes for future agents on anything the repo's agent instructions don't already record") {
				t.Errorf("kind %q %s: result step doesn't scope notes to what the agent instructions lack:\n%s", kind, name, got)
			}
			for _, step := range []string{"\n5. ", "\n6. Write your result", "\n7. Run `rotor job submit`"} {
				if !strings.Contains(got, step) {
					t.Errorf("kind %q %s: prompt lacks step %q:\n%s", kind, name, step, got)
				}
			}
		}
	}
}

func TestRenderBugPrompt(t *testing.T) {
	data := promptCases()["todo"]
	data.Kind = "bug"
	withTickets, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	data.ID, data.Tickets = "00042", nil
	ticketless, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	testFirst := []string{
		"reproduce the bug", "Reproduction", "commit it on its own, before any fix", "Leave that test unchanged",
		"Commit the fix", "Fix only this bug", "root cause", "the SHA of the test-only commit", "rotor job submit",
	}
	for _, want := range append(testFirst, "- 00001/02 Wire up", "`Rotor-Ticket: 00001/<NN>`", "rotor ticket done <NN>") {
		if !strings.Contains(withTickets, want) {
			t.Errorf("bug prompt with tickets lacks %q:\n%s", want, withTickets)
		}
	}
	for _, want := range append(testFirst, "`Rotor-Ticket: 00042`", "has no tickets") {
		if !strings.Contains(ticketless, want) {
			t.Errorf("ticketless bug prompt lacks %q:\n%s", want, ticketless)
		}
	}
	for _, not := range []string{"rotor ticket done", "<NN>", "Every ticket is done"} {
		if strings.Contains(ticketless, not) {
			t.Errorf("ticketless bug prompt has %q:\n%s", not, ticketless)
		}
	}
}

func TestRenderChorePrompt(t *testing.T) {
	data := promptCases()["todo"]
	data.Kind = "chore"
	withTickets, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	data.ID, data.Tickets = "00042", nil
	ticketless, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	chore := []string{
		"make no behaviour change", `"Outside touches"`, "raise it as a concern",
		"No agent grades a chore", "rotor runs the verify commands", "rotor job submit",
	}
	for _, want := range append(chore, "Stay inside the `touches` of the tickets", "- 00001/02 Wire up", "`Rotor-Ticket: 00001/<NN>`", "rotor ticket done <NN>") {
		if !strings.Contains(withTickets, want) {
			t.Errorf("chore prompt with tickets lacks %q:\n%s", want, withTickets)
		}
	}
	for _, want := range append(chore, "Stay inside the files the spec names", "`Rotor-Ticket: 00042`", "has no tickets") {
		if !strings.Contains(ticketless, want) {
			t.Errorf("ticketless chore prompt lacks %q:\n%s", want, ticketless)
		}
	}
	for _, not := range []string{"rotor ticket done", "<NN>"} {
		if strings.Contains(ticketless, not) {
			t.Errorf("ticketless chore prompt has %q:\n%s", not, ticketless)
		}
	}
}

func TestRenderSpikePrompt(t *testing.T) {
	data := spikeCase()
	got, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"`## Questions`", "Answer each question with evidence", "$ROTOR_RESULT", "a section per question",
		"a recommendation", "follow-up you recommend", "$ROTOR_PROPOSALS", "P<n>-<slug>.md", "after: [P<n>]", "without tickets",
		"Zero proposals is fine", "## Conclusion", "has a proposal", `rotor concern "<title>"`, "--body-file", "outside the spike's questions",
		data.Prototypes + "/<repo path>", "kept", "not the branch, which is deleted",
		"nothing from this branch is merged", "report.md", "rotor job submit",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("spike prompt lacks %q:\n%s", want, got)
		}
	}
	// " PR": $ROTOR_PROPOSALS has the letters too.
	for _, not := range []string{" PR", "Rotor-Ticket", "rotor ticket done", "<NN>", "discarded", "raised as concerns", "was raised as a concern"} {
		if strings.Contains(got, not) {
			t.Errorf("spike prompt has %q:\n%s", not, got)
		}
	}
}

func TestRenderTicketlessJobPrompt(t *testing.T) {
	data := promptCases()["todo"]
	data.Tickets = nil
	got, err := dispatch.RenderJobPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "`Rotor-Ticket: 00001`") || strings.Contains(got, "rotor ticket done") || strings.Contains(got, "<NN>") {
		t.Errorf("ticketless feature prompt:\n%s", got)
	}
}

func TestWorkerPromptOverrideOnlyForFeatures(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "custom.md", "custom {{.ID}}\n")
	data := promptCases()["todo"]
	for kind, custom := range map[string]bool{"": true, "feature": true, "bug": false, "chore": false, "spike": false} {
		data.Kind = kind
		got, err := dispatch.RenderJobPrompt(root, "custom.md", data)
		if err != nil {
			t.Fatal(err)
		}
		if (got == "custom 00001") != custom {
			t.Errorf("kind %q: prompt = %q, want the override %v", kind, got, custom)
		}
	}
}
