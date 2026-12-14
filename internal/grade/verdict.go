package grade

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// VerdictDir is where graders write verdicts, relative to the project's data directory.
const VerdictDir = home.State + "/verdicts"

// Verdicts.
const (
	Satisfied     = "satisfied"
	NeedsRevision = "needs_revision"
	Failed        = "failed"
)

// Verdict is a grader's verdict file (VerdictPath).
type Verdict struct {
	Verdict  string      `json:"verdict"`
	Criteria []Criterion `json:"criteria"`
	Feedback string      `json:"feedback,omitempty"`
}

// Criterion is one acceptance criterion as the grader judged it.
type Criterion struct {
	Text     string `json:"text"`
	Met      bool   `json:"met"`
	Evidence string `json:"evidence,omitempty"`
	// Advisory marks a warning: unmet, it doesn't keep the verdict from being satisfied (a
	// verify-only grade's touches criterion).
	Advisory bool `json:"advisory,omitempty"`
}

// Met counts the criteria met.
func (v Verdict) Met() int {
	n := 0
	for _, c := range v.Criteria {
		if c.Met {
			n++
		}
	}
	return n
}

// unmetRequired counts the unmet criteria that aren't advisory.
func (v Verdict) unmetRequired() int {
	n := 0
	for _, c := range v.Criteria {
		if !c.Met && !c.Advisory {
			n++
		}
	}
	return n
}

// VerdictPath is <data>/state/verdicts/<NNNNN>-<NN>.json for a ticket's grader, and
// <NNNNN>.json for a whole-unit grader judging the job itself (ticket.JobID).
func VerdictPath(data string, id ticket.ID) string {
	if id.IsJob() {
		return filepath.Join(data, VerdictDir, fmt.Sprintf("%05d.json", id.Job))
	}
	return filepath.Join(data, VerdictDir, fmt.Sprintf("%05d-%02d.json", id.Job, id.Number))
}

// RoundDir is where each grading round's verdict is kept, relative to the main checkout.
const RoundDir = home.State + "/rounds"

// RoundVerdictPath is <data>/state/rounds/<NNNNN>-<NN>.r<round>.json, the verdict a ticket's
// grader gave in round, and <NNNNN>.r<round>.json for the job itself (ticket.JobID: a whole-unit
// grader or a verify gate). Unlike VerdictPath it is never removed, reap included.
func RoundVerdictPath(data string, id ticket.ID, round int) string {
	if id.IsJob() {
		return filepath.Join(data, RoundDir, fmt.Sprintf("%05d.r%d.json", id.Job, round))
	}
	return filepath.Join(data, RoundDir, fmt.Sprintf("%05d-%02d.r%d.json", id.Job, id.Number, round))
}

// ReadVerdict reads and validates id's verdict. A missing file is an fs.ErrNotExist error.
func ReadVerdict(data string, id ticket.ID) (Verdict, error) {
	path := VerdictPath(data, id)
	b, err := os.ReadFile(path)
	if err != nil {
		return Verdict{}, err
	}
	v, err := ParseVerdict(b)
	if err != nil {
		return Verdict{}, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// ParseVerdict decodes and validates a verdict. Unknown fields are ignored.
func ParseVerdict(data []byte) (Verdict, error) {
	var v Verdict
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&v); err != nil {
		return Verdict{}, fmt.Errorf("not JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Verdict{}, errors.New("not JSON: data after the verdict object")
	}
	return v, v.Validate()
}

// Validate checks a verdict is one rotor can act on: a known verdict, at least one criterion, each
// with text; satisfied only with every criterion met but advisory ones; feedback for anything but
// satisfied.
func (v Verdict) Validate() error {
	switch v.Verdict {
	case Satisfied, NeedsRevision, Failed:
	default:
		return fmt.Errorf("verdict %q is not %s, %s or %s", v.Verdict, Satisfied, NeedsRevision, Failed)
	}
	if len(v.Criteria) == 0 {
		return errors.New("no criteria")
	}
	for i, c := range v.Criteria {
		if c.Text == "" {
			return fmt.Errorf("criterion %d has no text", i+1)
		}
	}
	if unmet := v.unmetRequired(); v.Verdict == Satisfied && unmet > 0 {
		return fmt.Errorf("satisfied with %d unmet criteria", unmet)
	}
	if v.Verdict != Satisfied && v.Feedback == "" {
		return fmt.Errorf("%s with no feedback", v.Verdict)
	}
	return nil
}
