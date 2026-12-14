package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

// mergesAfterBoard has 00021 merging after 00012, which is still in review, and 00023 merging
// after 00024, which failed, and 00025, which is done.
func mergesAfterBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{Config: config.Default("/repo")})
	for path, spec := range map[string]string{
		"jobs/infra-00012/spec.md":  "---\nstatus: review\nbranch: rotor/00012-infra\n---\n# Terraform module\n",
		"jobs/live-00021/spec.md":   "---\nstatus: merging\nmerges_after: [\"00012\"]\nbranch: rotor/00021-live\n---\n# Live state\n",
		"jobs/app-00023/spec.md":    "---\nstatus: merging\nmerges_after: [\"00024\", \"00025\"]\nbranch: rotor/00023-app\n---\n# App on the new API\n",
		"jobs/api-00024/spec.md":    "---\nstatus: failed\nbranch: rotor/00024-api\n---\n# New API\n",
		"jobs/client-00025/spec.md": "---\nstatus: done\n---\n# Client\n",
	} {
		testutil.WriteFile(t, b.root, path, spec)
	}
	b.reload(t)
	return b
}

// A merging job held by its merges_after shows "waiting on" on its card.
func TestGoldenMergesAfterCards(t *testing.T) {
	b := mergesAfterBoard(t)
	var out strings.Builder
	for _, serial := range []int{21, 23} {
		for _, l := range b.jobCard(b.files.Jobs[serial], 48) {
			out.WriteString(l + "\n")
		}
		out.WriteString("\n")
	}
	golden(t, "merges_after_cards", out.String())
	plain := ansi.Strip(out.String())
	for _, w := range []string{"⧗ waiting on 00012", "⧗ waiting on 00024"} {
		if !strings.Contains(plain, w) {
			t.Errorf("cards lack %q:\n%s", w, plain)
		}
	}
	if _, ok := b.jobCallout(b.files.Jobs[21]); ok {
		t.Error("a job waiting on one in review is a callout")
	}
}

// A job it merges after failed: the waiting job is a callout naming it, and the expanded pane
// lists its merges_after with their statuses.
func TestGoldenMergesAfterFailedCallout(t *testing.T) {
	b := mergesAfterBoard(t)
	b.pickJob(t, 23)
	out := b.Render()
	golden(t, "merges_after_callout", out)
	pane := strings.Join(paneLines(t, out, "─ 00023"), "\n")
	if !strings.Contains(pane, "merges after 00024 New API, which failed") {
		t.Errorf("pane lacks the callout:\n%s", pane)
	}
	send(t, b.Model, tea.WindowSizeMsg{Width: 140, Height: 44}, key("tab"))
	pane = strings.Join(paneLines(t, b.Render(), "─ 00023"), "\n")
	for _, w := range []string{"Merges after", "00024 failed New API", "00025 done Client"} {
		if !strings.Contains(pane, w) {
			t.Errorf("expanded pane lacks %q:\n%s", w, pane)
		}
	}
}
