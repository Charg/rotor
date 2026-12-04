package dispatch_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
)

func TestRenderFeaturePrompt(t *testing.T) {
	data := dispatch.FeaturePromptData{
		ID: "00001", Title: "Dispatch", SpecPath: "/r/.scratch/f-00001/spec.md", Branch: "rotor/00001-f",
		Worktree: "/wt/00001", Root: "/r", Result: "/r/.rotor/results/00001.md", Verify: []string{"just lint", "just test"},
		Project: "proj", Tickets: []dispatch.PromptTicket{{ID: "00001/02", Title: "Wire up", Path: "/r/.scratch/f-00001/issues/02-w.md"}},
	}
	got, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"feature 00001: Dispatch", data.SpecPath, data.Branch, data.Worktree, data.Result,
		"- 00001/02 Wire up: " + data.Tickets[0].Path, "`just lint`; `just test`;", "rotor feature submit", "rotor feature ask", `rotor concern "<title>"`,
		"rotor owns the PR", "Don't open, comment on, merge or close the PR yourself, and don't push",
		"rotor sends you a message starting `rotor:`", "Treat it as a new round", "passed to the next worker",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}

	root := t.TempDir()
	testutil.WriteFile(t, root, ".rotor/worker-prompt.md", "work on {{.ID}} in {{.Worktree}}\n")
	got, err = dispatch.RenderFeaturePrompt(root, ".rotor/worker-prompt.md", data)
	if err != nil || got != "work on 00001 in /wt/00001" {
		t.Errorf("override = %q, %v", got, err)
	}

	testutil.WriteFile(t, root, "bad.md", "{{.Nope}}")
	if _, err := dispatch.RenderFeaturePrompt(root, "bad.md", data); err == nil {
		t.Error("unknown field: want error")
	}
	if _, err := dispatch.RenderFeaturePrompt(root, "missing.md", data); err == nil || !strings.Contains(err.Error(), "worker prompt") {
		t.Errorf("missing override: err = %v", err)
	}
}

// TestFeaturePromptUnchanged pins the feature kind's prompt to what the single-file template
// rendered before the prompt was split into a frame and kind sections.
func TestFeaturePromptUnchanged(t *testing.T) {
	for name, data := range promptCases() {
		t.Run(name, func(t *testing.T) {
			got, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", "feature-prompt-"+name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			if got+"\n" != string(want) {
				t.Errorf("prompt changed:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestRenderBugPrompt(t *testing.T) {
	data := promptCases()["todo"]
	data.Kind = "bug"
	withTickets, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	data.ID, data.Tickets = "00042", nil
	ticketless, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	testFirst := []string{
		"reproduce the bug", "Reproduction", "commit it on its own, before any fix", "Leave that test unchanged",
		"Commit the fix", "Fix only this bug", "root cause", "the SHA of the test-only commit", "rotor feature submit",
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
	withTickets, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	data.ID, data.Tickets = "00042", nil
	ticketless, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	chore := []string{
		"make no behaviour change", `"Outside touches"`, "raise it as a concern",
		"No agent grades a chore", "rotor runs the verify commands", "rotor feature submit",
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
	data := promptCases()["todo"]
	data.Kind, data.ID, data.Tickets = "spike", "00042", nil
	got, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"`## Questions`", "Answer each question with evidence", "$ROTOR_RESULT", "a section per question",
		"a recommendation", "follow-ups", `rotor concern "<title>"`, "--body-file", "discarded",
		"nothing from this branch is merged", "report.md", "rotor feature submit",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("spike prompt lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"PR", "Rotor-Ticket", "rotor ticket done", "<NN>"} {
		if strings.Contains(got, not) {
			t.Errorf("spike prompt has %q:\n%s", not, got)
		}
	}
}

func TestRenderTicketlessFeaturePrompt(t *testing.T) {
	data := promptCases()["todo"]
	data.Tickets = nil
	got, err := dispatch.RenderFeaturePrompt(t.TempDir(), "", data)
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
		got, err := dispatch.RenderFeaturePrompt(root, "custom.md", data)
		if err != nil {
			t.Fatal(err)
		}
		if (got == "custom 00001") != custom {
			t.Errorf("kind %q: prompt = %q, want the override %v", kind, got, custom)
		}
	}
}
