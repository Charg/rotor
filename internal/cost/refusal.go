package cost

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// RefusalKind is what an API refusal means for rotor.
type RefusalKind string

// Refusal kinds (RefusalKinds classifies an entry into one).
const (
	// RefusalLimit: the account is over its usage limit (five-hour, weekly, ...).
	RefusalLimit RefusalKind = "limit"
	// RefusalPoisoned: the session is bricked: every request fails with the previous_message_id
	// 400 (anthropics/claude-code#107331, #58427) until the transcript is trimmed.
	RefusalPoisoned RefusalKind = "poisoned"
	// RefusalAuth: the login expired; only a person logging in again clears it.
	RefusalAuth RefusalKind = "auth"
	// RefusalThrottle: the server is limiting requests for a while; not the account's limit.
	RefusalThrottle RefusalKind = "throttle"
	// RefusalOther: some other API error Claude Code wrote (server_error, model_not_found, ...).
	RefusalOther RefusalKind = "other"
)

// Refused is the API refusal a session's turn ended on (Refusal).
type Refused struct {
	Kind RefusalKind `json:"kind"`
	// Error is the entry's raw error value ("rate_limit", "authentication_failed", ...).
	Error string `json:"error,omitempty"`
	// RateLimitType is quotaLimits.rateLimitType when the entry has one ("five_hour", "seven_day").
	RateLimitType string `json:"rate_limit_type,omitempty"`
	// Text is the message Claude Code showed.
	Text string `json:"text"`
	// At is the entry's timestamp.
	At time.Time `json:"at,omitzero"`
}

// APIError is the part of a synthetic API-error entry (isApiErrorMessage) the rules read.
type APIError struct {
	Error         string
	Text          string
	Status        int  // apiErrorStatus, 0 when absent
	HasQuota      bool // quotaLimits is present
	QuotaRejected bool // quotaLimits.status is "rejected"
	RateLimitType string
}

// RefusalRule is one entry of RefusalKinds: entries Match matches are of Kind.
type RefusalRule struct {
	Kind  RefusalKind
	Match func(APIError) bool
}

// UsageLimitPatterns are the phrases taken to mean the account's usage limit, the fallback for an
// entry without quotaLimits (claudeflow's list, plus Claude Code's "hit your ... limit").
var UsageLimitPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)usage limit`),
	regexp.MustCompile(`(?i)rate limit (reached|exceeded)`),
	regexp.MustCompile(`(?i)rate[_-]limit[_-]error`),
	regexp.MustCompile(`(?i)too many requests`),
	regexp.MustCompile(`(?i)quota exceeded`),
	regexp.MustCompile(`(?i)exceeded your (current )?quota`),
	regexp.MustCompile(`(?i)limit will reset at`),
	regexp.MustCompile(`(?i)hit your (\w+ )?limit`),
}

const notUsage = "not your usage limit"

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// RefusalKinds classifies a synthetic API-error entry: the first rule that matches wins, and an
// entry none matches is RefusalOther.
//
// This is a heuristic over Claude Code's transcript records, which are not a contract: when a
// refusal stops being recognised (or a new one appears), this list and the fixtures pinning it
// (internal/cost/testdata/refusal-*.jsonl, labelled with their source in its README) are what to
// update. Only entries Claude Code wrote itself are classified, never tool output or the agent's
// own text (Refusal).
var RefusalKinds = []RefusalRule{
	{RefusalLimit, func(e APIError) bool { return e.QuotaRejected }},
	{RefusalPoisoned, func(e APIError) bool { return strings.Contains(e.Text, "previous_message_id") }},
	{RefusalAuth, func(e APIError) bool {
		return e.Error == "authentication_failed" || strings.Contains(e.Text, "/login") ||
			containsFold(e.Text, "OAuth access token has expired")
	}},
	{RefusalThrottle, func(e APIError) bool {
		return (e.Error == "rate_limit" && containsFold(e.Text, notUsage)) || (e.Status == 429 && !e.HasQuota)
	}},
	{RefusalLimit, func(e APIError) bool {
		if containsFold(e.Text, notUsage) {
			return false
		}
		for _, p := range UsageLimitPatterns {
			if p.MatchString(e.Text) {
				return true
			}
		}
		return false
	}},
}

// Classify returns e's kind by RefusalKinds.
func Classify(e APIError) RefusalKind {
	for _, r := range RefusalKinds {
		if r.Match(e) {
			return r.Kind
		}
	}
	return RefusalOther
}

// rateLimitTypePattern is what a quotaLimits.rateLimitType rotor keeps looks like (five_hour,
// seven_day): anything else in a transcript is dropped, since the value goes into mgmt's escalation
// line.
var rateLimitTypePattern = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// RefusalWindow is how much of a transcript's end Refusal reads: transcripts grow large, and the
// entry it looks for is at the end.
const RefusalWindow = 256 << 10

// entry is the part of a transcript line Refusal reads.
type entry struct {
	Type              string    `json:"type"`
	Timestamp         time.Time `json:"timestamp"`
	IsAPIErrorMessage bool      `json:"isApiErrorMessage"`
	Error             string    `json:"error"`
	APIErrorStatus    int       `json:"apiErrorStatus"`
	QuotaLimits       *struct {
		Status        string `json:"status"`
		RateLimitType string `json:"rateLimitType"`
	} `json:"quotaLimits"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// text is the entry's message text: its text blocks joined, or a string content.
func (e entry) text() string {
	var s string
	if json.Unmarshal(e.Message.Content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(e.Message.Content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" && (b.Type == "" || b.Type == "text") {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// Refusal reads the transcript at path and reports the API refusal its last turn ended on: its
// last assistant entry, skipping the bookkeeping lines written after it (last-prompt, ai-title,
// permission-mode, file-history-snapshot, any type but user or assistant), when that entry is a
// synthetic API error (isApiErrorMessage). A user entry after it means the agent has moved on, and
// tool results, user messages and the agent's own text are never classified. ok is false when the
// turn didn't end on a refusal. Only the last RefusalWindow bytes are read.
func Refusal(path string) (Refused, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return Refused{}, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return Refused{}, false, err
	}
	off := max(info.Size()-RefusalWindow, 0)
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return Refused{}, false, err
	}
	lines := bytes.Split(buf, []byte("\n"))
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // the window starts mid-line
	}
	for _, l := range slices.Backward(lines) {
		raw := bytes.TrimSpace(l)
		if len(raw) == 0 {
			continue
		}
		var e entry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		switch e.Type {
		case "user":
			return Refused{}, false, nil
		case "assistant":
			if !e.IsAPIErrorMessage {
				return Refused{}, false, nil
			}
			ae := APIError{Error: e.Error, Text: e.text(), Status: e.APIErrorStatus}
			if q := e.QuotaLimits; q != nil {
				ae.HasQuota, ae.QuotaRejected = true, q.Status == "rejected"
				// It reaches mgmt's terminal and the event log: only a short token is kept.
				if rateLimitTypePattern.MatchString(q.RateLimitType) {
					ae.RateLimitType = q.RateLimitType
				}
			}
			return Refused{Kind: Classify(ae), Error: e.Error, RateLimitType: ae.RateLimitType, Text: ae.Text, At: e.Timestamp}, true, nil
		}
	}
	return Refused{}, false, nil
}
