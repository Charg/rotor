package merge_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/merge"
)

func TestParseReplies(t *testing.T) {
	points := []string{"PRRT_1", "PRR_a"}
	got, err := merge.ParseReplies([]byte(`[
		{"key": "PRRT_1", "verdict": "fixed", "reply": "Renamed it in abc1234."},
		{"key": "PRR_a", "verdict": "asked", "reply": "Asked the maintainers; kept as is for now."}
	]`), points)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Key != "PRRT_1" || got[0].Verdict != "fixed" || got[1].Reply == "" {
		t.Fatalf("replies %+v", got)
	}
	// A point left out is for the caller to refuse.
	if _, err := merge.ParseReplies([]byte(`[{"key": "PRR_a", "verdict": "declined", "reply": "No."}]`), points); err != nil {
		t.Fatal(err)
	}
}

func TestParseRepliesRejects(t *testing.T) {
	points := []string{"PRRT_1", "PRR_a"}
	for _, tc := range []struct{ name, in, want string }{
		{"not JSON", "{", "not a JSON list"},
		{"unknown verdict", `[{"key": "PRRT_1", "verdict": "ignored", "reply": "x"}]`, `verdict "ignored"`},
		{"empty reply", `[{"key": "PRRT_1", "verdict": "fixed", "reply": "  "}]`, "empty reply"},
		{"unknown key", `[{"key": "PRRT_9", "verdict": "fixed", "reply": "x"}]`, `key "PRRT_9" is not one of`},
		{"duplicate key", `[{"key": "PRR_a", "verdict": "fixed", "reply": "x"}, {"key": "PRR_a", "verdict": "declined", "reply": "y"}]`, "a second reply to PRR_a"},
	} {
		if _, err := merge.ParseReplies([]byte(tc.in), points); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}
