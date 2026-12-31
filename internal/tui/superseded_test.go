package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// supersededBoard has failed job 00030 superseded by 00031 (in review) and 00032 (done), and
// 00033 ready, blocked by 00030 and by 00035 (in progress), and 00034 merging after 00030.
func supersededBoard(t *testing.T) *actionBoard {
	t.Helper()
	b := newActionBoard(t, Options{Config: config.Default("/repo")})
	for path, spec := range map[string]string{
		"jobs/big-00030/spec.md":   "---\nstatus: superseded\nsuperseded_by: [\"00031\", \"00032\"]\n---\n# Too big\n",
		"jobs/half-00031/spec.md":  "---\nstatus: review\n---\n# First half\n",
		"jobs/other-00032/spec.md": "---\nstatus: done\n---\n# Second half\n",
		"jobs/after-00033/spec.md": "---\nstatus: ready\nblocked_by: [\"00030\", \"00035\"]\n---\n# After\n",
		"jobs/prep-00035/spec.md":  "---\nstatus: in-progress\n---\n# Prep\n",
		"jobs/late-00034/spec.md":  "---\nstatus: merging\nmerges_after: [\"00030\"]\nbranch: rotor/00034-late\n---\n# Late\n",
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
	if got := b.state().Blockers(b.files.Jobs[33]); !slices.Equal(got, []int{30, 35}) {
		t.Errorf("blockers = %v, want 00030 while 00031 isn't done, and 00035", got)
	}
	b.showDone = true
	var inDone bool
	for _, c := range b.columns() {
		for _, f := range c.cards {
			if f.Serial == 30 {
				if c.status != ticket.Done {
					t.Errorf("superseded job in column %s, want done", c.status)
				}
				inDone = true
			}
		}
		if c.status == ticket.Superseded {
			t.Error("a superseded column")
		}
	}
	if !inDone {
		t.Error("superseded job in no column")
	}
	if g := sectionOf(b, 30); g != "Done" {
		t.Errorf("superseded job in section %q, want Done", g)
	}
	b.files.Jobs[31].Status = ticket.Done
	if got := b.state().Blockers(b.files.Jobs[33]); !slices.Equal(got, []int{35}) {
		t.Errorf("blockers = %v once the replacements are done, want 00035", got)
	}
}

// sectionOf is the title of the attention-list section that holds job serial, "" for none.
func sectionOf(b *actionBoard, serial int) string {
	for _, g := range b.sections() {
		for _, f := range g.cards {
			if f.Serial == serial {
				return g.title
			}
		}
	}
	return ""
}

// The detail of a job blocked by, or merging after, a superseded job names its replacements
// until they are done.
func TestSupersededDetail(t *testing.T) {
	b := supersededBoard(t)
	after, late := b.files.Jobs[33], b.files.Jobs[34]
	want := "00030 superseded by 00031, 00032"
	check := func(when string, held bool) {
		t.Helper()
		if got := len(b.state().MergeWaiting(late)) == 1; got != held {
			t.Errorf("%s: mergeWaiting = %v", when, b.state().MergeWaiting(late))
		}
		for name, lines := range map[string][]string{
			"blockerLines": b.blockerLines(after),
			"jobFacts":     b.jobFacts(after),
		} {
			if got := strings.Contains(ansi.Strip(strings.Join(lines, "\n")), "superseded by"); got != held {
				t.Errorf("%s: %s = %q, want superseded line %v", when, name, lines, held)
			}
		}
		if ml := ansi.Strip(strings.Join(b.mergesAfterLines(late), "\n")); !strings.Contains(ml, want) {
			t.Errorf("%s: mergesAfterLines = %q", when, ml)
		}
	}
	check("a replacement in review", true)
	b.files.Jobs[31].Status = ticket.Done
	check("replacements done", false)
	// The resolved blocker drops out of the facts; the unresolved one stays.
	facts := ansi.Strip(strings.Join(b.jobFacts(after), "\n"))
	if !strings.Contains(facts, "00035") || strings.Contains(facts, "00030") {
		t.Errorf("jobFacts = %q, want 00035 listed and 00030 gone", facts)
	}
}

// Jumping to a superseded job opens the collapsed Done column it shows in.
func TestJumpToSuperseded(t *testing.T) {
	b := supersededBoard(t)
	b.showDone = false
	b.jumpTo(ticket.JobID(30))
	if !b.showDone || b.sel != ticket.JobID(30) {
		t.Errorf("showDone %v, sel %s", b.showDone, b.sel)
	}
}
