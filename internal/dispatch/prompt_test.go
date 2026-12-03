package dispatch_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/testutil"
)

func TestRenderPrompt(t *testing.T) {
	data := dispatch.PromptData{
		ID: "00001/04", Title: "Dispatch", TicketPath: "/r/.scratch/f-00001/issues/04-d.md",
		SpecPath: "/r/.scratch/f-00001/spec.md", Branch: "rotor/00001-04-d", Worktree: "/wt/00001-04",
		Result: "/r/.rotor/results/00001-04.md", Verify: []string{"just lint", "just test"},
	}
	got, err := dispatch.RenderPrompt(t.TempDir(), "", data)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ticket 00001/04: Dispatch", data.TicketPath, data.SpecPath, data.Branch, data.Result,
		"`just lint`; `just test`;", "rotor ticket submit", "rotor ticket ask", `rotor concern "<title>"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}

	root := t.TempDir()
	testutil.WriteFile(t, root, ".rotor/worker-prompt.md", "work on {{.ID}} in {{.Worktree}}\n")
	got, err = dispatch.RenderPrompt(root, ".rotor/worker-prompt.md", data)
	if err != nil || got != "work on 00001/04 in /wt/00001-04" {
		t.Errorf("override = %q, %v", got, err)
	}

	testutil.WriteFile(t, root, "bad.md", "{{.Nope}}")
	if _, err := dispatch.RenderPrompt(root, "bad.md", data); err == nil {
		t.Error("unknown field: want error")
	}
}
