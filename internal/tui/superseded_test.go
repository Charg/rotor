package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// supersededBoard has failed job 00030 superseded by 00031 (in review) and 00032 (done), and
// 00033 ready, blocked by 00030.
func supersededBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{Config: config.Default("/repo")})
	for path, spec := range map[string]string{
		"jobs/big-00030/spec.md":   "---\nstatus: superseded\nsuperseded_by: [\"00031\", \"00032\"]\n---\n# Too big\n",
		"jobs/half-00031/spec.md":  "---\nstatus: review\n---\n# First half\n",
		"jobs/other-00032/spec.md": "---\nstatus: done\n---\n# Second half\n",
		"jobs/after-00033/spec.md": "---\nstatus: ready\nblocked_by: [\"00030\"]\n---\n# After\n",
	} {
		testutil.WriteFile(t, b.root, path, spec)
	}
	b.reload(t)
	return b
}

// A superseded job shows in Done, struck through, naming its replacements; a job blocked by it
// waits until they are all done.
func TestGoldenSupersededCards(t *testing.T) {
	b := supersededBoard(t)
	var out strings.Builder
	for _, serial := range []int{30, 33} {
		for _, l := range b.jobCard(b.files.Jobs[serial], 48) {
			out.WriteString(l + "\n")
		}
		out.WriteString("\n")
	}
	golden(t, "superseded_cards", out.String())
	plain := ansi.Strip(out.String())
	for _, w := range []string{"superseded by 00031, 00032", "00030"} {
		if !strings.Contains(plain, w) {
			t.Errorf("cards lack %q:\n%s", w, plain)
		}
	}
	if got := b.jobBlockers(b.files.Jobs[33]); got != "00030" {
		t.Errorf("blockers = %q, want 00030 while 00031 isn't done", got)
	}
	for _, c := range b.columns() {
		for _, f := range c.cards {
			if f.Serial == 30 && c.status != ticket.Done {
				t.Errorf("superseded job in column %s, want done", c.status)
			}
		}
		if c.status == ticket.Superseded {
			t.Error("a superseded column")
		}
	}
	b.files.Jobs[31].Status = ticket.Done
	if got := b.jobBlockers(b.files.Jobs[33]); got != "" {
		t.Errorf("blockers = %q once the replacements are done", got)
	}
}
