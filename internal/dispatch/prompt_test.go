package dispatch_test

import (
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
