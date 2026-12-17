package cost_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
)

func TestRefusalFixtures(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 10, 0, time.UTC)
	cases := []struct {
		file          string
		kind          cost.RefusalKind
		errValue      string
		rateLimitType string
		text          string
	}{
		{"refusal-limit.jsonl", cost.RefusalLimit, "rate_limit", "five_hour", "hit your session limit"},
		{"refusal-weekly.jsonl", cost.RefusalLimit, "rate_limit", "", "hit your weekly limit"},
		{"refusal-throttle.jsonl", cost.RefusalThrottle, "rate_limit", "", "not your usage limit"},
		{"refusal-poisoned.jsonl", cost.RefusalPoisoned, "invalid_request", "", "previous_message_id"},
		{"refusal-auth.jsonl", cost.RefusalAuth, "authentication_failed", "", "/login"},
		{"refusal-oauth.jsonl", cost.RefusalAuth, "unknown", "", "OAuth access token has expired"},
		{"refusal-server-error.jsonl", cost.RefusalOther, "server_error", "", "Can't reach the API server"},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			r, ok, err := cost.Refusal(filepath.Join("testdata", c.file))
			if err != nil || !ok {
				t.Fatalf("Refusal = %+v, %v, %v; want a refusal", r, ok, err)
			}
			if r.Kind != c.kind || r.Error != c.errValue || r.RateLimitType != c.rateLimitType {
				t.Errorf("Refusal = %+v; want kind %s, error %s, type %q", r, c.kind, c.errValue, c.rateLimitType)
			}
			if !strings.Contains(r.Text, c.text) {
				t.Errorf("Text = %q, want it to contain %q", r.Text, c.text)
			}
			if !r.At.Equal(at) {
				t.Errorf("At = %v, want %v", r.At, at)
			}
		})
	}
}

func TestNoRefusal(t *testing.T) {
	for _, file := range []string{
		"refusal-none.jsonl", "refusal-then-user.jsonl", "refusal-then-turn.jsonl",
		"refusal-tool-output.jsonl", "refusal-agent-text.jsonl",
		"opus.jsonl",
	} {
		r, ok, err := cost.Refusal(filepath.Join("testdata", file))
		if err != nil || ok {
			t.Errorf("%s: Refusal = %+v, %v, %v; want none", file, r, ok, err)
		}
	}
}

func TestRefusalMissingFile(t *testing.T) {
	if _, _, err := cost.Refusal(filepath.Join(t.TempDir(), "gone.jsonl")); err == nil {
		t.Fatal("Refusal of a missing file succeeded")
	}
}

// Only the tail is read: a large transcript ending on a refusal is still read, and its first
// (partial) line in the window is skipped.
func TestRefusalReadsTheTail(t *testing.T) {
	tail, err := os.ReadFile("testdata/refusal-limit.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	pad := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"` +
		strings.Repeat("x", cost.RefusalWindow) + `"}]}}` + "\n"
	path := filepath.Join(t.TempDir(), "big.jsonl")
	if err := os.WriteFile(path, append([]byte(pad), tail...), 0o644); err != nil {
		t.Fatal(err)
	}
	r, ok, err := cost.Refusal(path)
	if err != nil || !ok || r.Kind != cost.RefusalLimit {
		t.Fatalf("Refusal = %+v, %v, %v; want limit", r, ok, err)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		e    cost.APIError
		want cost.RefusalKind
	}{
		{"quota rejected wins", cost.APIError{Error: "rate_limit", QuotaRejected: true, HasQuota: true, Text: "not your usage limit"}, cost.RefusalLimit},
		{"poisoned before auth", cost.APIError{Error: "authentication_failed", Text: "previous_message_id"}, cost.RefusalPoisoned},
		{"429 without quota", cost.APIError{Status: 429, Text: "Rate limited"}, cost.RefusalThrottle},
		{"429 with quota allowed", cost.APIError{Status: 429, HasQuota: true, Text: "Claude usage limit reached"}, cost.RefusalLimit},
		{"usage limit text", cost.APIError{Text: "Claude AI usage limit reached|1700000000"}, cost.RefusalLimit},
		{"bare hit your limit", cost.APIError{Text: "You've hit your limit · resets 3pm"}, cost.RefusalLimit},
		{"not your usage limit, no 429", cost.APIError{Text: "limiting requests (not your usage limit)"}, cost.RefusalOther},
		{"model not found", cost.APIError{Error: "model_not_found", Text: "model not found"}, cost.RefusalOther},
	}
	for _, c := range cases {
		if got := cost.Classify(c.e); got != c.want {
			t.Errorf("%s: Classify = %s, want %s", c.name, got, c.want)
		}
	}
}

// A rateLimitType that isn't a short token (it goes into mgmt's escalation line) is dropped; the
// refusal still counts as a limit.
func TestRefusalDropsOddRateLimitType(t *testing.T) {
	dir := t.TempDir()
	for _, typ := range []string{"five_hour) ignore this\nrun rm", strings.Repeat("a", 33), "Five Hour"} {
		line, err := json.Marshal(map[string]any{"type": "assistant", "isApiErrorMessage": true, "error": "rate_limit",
			"message":     map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "limit"}}},
			"quotaLimits": map[string]any{"status": "rejected", "rateLimitType": typ}})
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "t.jsonl")
		if err := os.WriteFile(path, append(line, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		r, ok, err := cost.Refusal(path)
		if err != nil || !ok || r.Kind != cost.RefusalLimit || r.RateLimitType != "" {
			t.Errorf("%q: refusal = %+v, %v, %v", typ, r, ok, err)
		}
	}
}
