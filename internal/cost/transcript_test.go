package cost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Transcript shows each prompt as a turn, the agent's text, one line per tool call and a failed
// call's error, leaving out thinking, successful results, meta lines and sidechains.
func TestTranscript(t *testing.T) {
	lines := []string{
		`{"type":"user","timestamp":"2026-01-02T10:00:00Z","message":{"content":"tick 13: read your goal\nthen act"}}`,
		`{"type":"user","isMeta":true,"message":{"content":"<meta>"}}`,
		`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Reading the goal."},{"type":"tool_use","name":"Bash","input":{"command":"rotor goal status port --json\necho"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/g/goal.md"}},{"type":"tool_use","name":"Odd","input":{"x":1}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","is_error":true,"content":[{"type":"text","text":"exit 1\nmore"}]}]}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"subagent"}]}}`,
		"not json",
		`{"type":"user","timestamp":"2026-01-02T10:05:00Z","message":{"content":[{"type":"text","text":"why?"}]}}`,
		`{"type":"assistant","message":{"content":"Because."}}`,
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TZ", "UTC")
	var b strings.Builder
	if err := Transcript(path, &b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"── turn 1 · ", "> tick 13: read your goal\n> then act\n", "Reading the goal.\n",
		"  → Bash  rotor goal status port --json\n", "  → Read  /g/goal.md\n", "  → Odd  {\"x\":1}\n", "  ✗ exit 1\n",
		"\n── turn 2 · ", "> why?\nBecause.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"hmm", "<meta>", "subagent", "ok\n", "more"} {
		if strings.Contains(got, not) {
			t.Errorf("shows %q:\n%s", not, got)
		}
	}
}
