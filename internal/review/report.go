package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// Severities of a finding. A reviewer reports blocking, advisory or pre-existing; only the judge
// sets the final one, and only the judge rejects.
const (
	Blocking    = "blocking"
	Advisory    = "advisory"
	PreExisting = "pre-existing"
	Rejected    = "rejected"
)

// Verdicts of a report.
const (
	Approved         = "approved"
	ChangesRequested = "changes_requested"
)

// Reviewer statuses in a report, beside Skipped.
const (
	Reported = "reported"
	Failed   = "failed"
)

// Finding is one problem a reviewer found, or the judge's ruling on it.
type Finding struct {
	ID       string `json:"id,omitempty"`
	Reviewer string `json:"reviewer,omitempty"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// Evidence backs the finding: a failing test, command output, or a trace through file:line.
	// A blocking finding needs it.
	Evidence string `json:"evidence,omitempty"`
	Fix      string `json:"fix,omitempty"`
	// Resolves, in a report, names an earlier round's blocking finding this round finds fixed.
	Resolves string `json:"resolves,omitempty"`
	// Reason says why the judge rejected or downgraded the finding.
	Reason string `json:"reason,omitempty"`
	// Concern is the concern a pre-existing finding was filed as.
	Concern string `json:"concern,omitempty"`
}

// Where is the finding's file:line, file, or "".
func (f Finding) Where() string {
	switch {
	case f.File == "":
		return ""
	case f.Line > 0:
		return fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	return f.File
}

// Findings is a reviewer's findings file (FindingsPath).
type Findings struct {
	Reviewer string    `json:"reviewer,omitempty"`
	Findings []Finding `json:"findings"`
	// Problem, in a round file, marks a reviewer that failed: why its output was unusable twice.
	Problem string `json:"problem,omitempty"`
}

// ReviewerStatus is how a reviewer did in a round: it reported, failed twice, or was skipped.
type ReviewerStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	// Problem is why a failed reviewer's output was unusable.
	Problem string `json:"problem,omitempty"`
}

// Report is the judge's report on a round (ReportPath, RoundPath). rotor sets its SHA, Round,
// Reviewers and Config itself from its records; the judge writes the verdict and the findings.
type Report struct {
	Verdict   string           `json:"verdict"`
	SHA       string           `json:"sha"`
	Round     int              `json:"round,omitempty"`
	Reviewers []ReviewerStatus `json:"reviewers"`
	Findings  []Finding        `json:"findings"`
	// Config is the fingerprint of the config the round ran under: the judge's command and each
	// reviewer it covered (currentConfig). An approval carries over only while it is unchanged. ""
	// in a report from before fingerprints, which counts as unchanged.
	Config string `json:"config,omitempty"`
	// Kept, on a report rotor wrote with no agents, is the SHA of the approval it carried over.
	Kept string `json:"kept,omitempty"`
	// Problem, in a round file, marks a judge that failed: why its report was unusable twice.
	Problem string `json:"problem,omitempty"`
	// Waived, set by Waive on the last report (ReportPath) only, records that a person waived
	// review (rotor job waive): the job went to merging whatever this report found.
	Waived *Waiver `json:"waived,omitempty"`
}

// Waiver is a person's waiving of review: why, and when.
type Waiver struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// Waive records on job serial's last report (ReportPath) that a person waived review for reason,
// so the PR body lists its blocking findings as waived (merge.ReviewNotes). A job with no report
// yet (waived in its first round, or its judge failed) gets one holding only the waiver.
func Waive(data string, serial int, reason string, at time.Time) error {
	rep, ok, err := LoadReport(data, serial)
	if err != nil {
		return err
	}
	if !ok {
		rep = Report{Reviewers: []ReviewerStatus{}, Findings: []Finding{}}
	}
	rep.Waived = &Waiver{Reason: reason, At: at.UTC()}
	return writeJSON(ReportPath(data, serial), rep)
}

// With returns the findings of r whose severity is one of severities, in order.
func (r Report) With(severities ...string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if slices.Contains(severities, f.Severity) {
			out = append(out, f)
		}
	}
	return out
}

// FailedReviewers lists the reviewers of r that failed.
func (r Report) FailedReviewers() []ReviewerStatus {
	var out []ReviewerStatus
	for _, s := range r.Reviewers {
		if s.Status == Failed {
			out = append(out, s)
		}
	}
	return out
}

// decode decodes exactly one JSON object from data into v.
func decode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("not JSON: data after the object")
	}
	return nil
}

// ParseFindings decodes and validates a reviewer's findings file. blocking is false for a
// reviewer capped at advisory, which must report no blocking finding. Unknown fields are ignored.
func ParseFindings(data []byte, blocking bool) (Findings, error) {
	var fs Findings
	if err := decode(data, &fs); err != nil {
		return Findings{}, err
	}
	if fs.Findings == nil {
		return Findings{}, errors.New(`no "findings" list (write [] when there are none)`)
	}
	for i, f := range fs.Findings {
		name := fmt.Sprintf("finding %d", i+1)
		if f.Title != "" {
			name += fmt.Sprintf(" (%q)", f.Title)
		}
		switch {
		case !slices.Contains([]string{Blocking, Advisory, PreExisting}, f.Severity):
			return Findings{}, fmt.Errorf("%s: severity %q is not %s, %s or %s", name, f.Severity, Blocking, Advisory, PreExisting)
		case f.Title == "":
			return Findings{}, fmt.Errorf("%s has no title", name)
		case f.Severity == Blocking && !blocking:
			return Findings{}, fmt.Errorf("%s is blocking, but this reviewer is capped at advisory", name)
		case f.Line < 0:
			return Findings{}, fmt.Errorf("%s: line %d", name, f.Line)
		}
	}
	return fs, nil
}

// ParseReport decodes and validates the judge's report. blocking maps each reviewer of the round
// to whether it may block: a finding of a reviewer mapped to false can't be blocking. The report
// must have a known verdict, findings with unique ids, a known severity and a title, evidence on
// every blocking finding, and changes_requested exactly when a finding is blocking.
func ParseReport(data []byte, blocking map[string]bool) (Report, error) {
	var r Report
	if err := decode(data, &r); err != nil {
		return Report{}, err
	}
	if r.Verdict != Approved && r.Verdict != ChangesRequested {
		return Report{}, fmt.Errorf("verdict %q is not %s or %s", r.Verdict, Approved, ChangesRequested)
	}
	ids := map[string]bool{}
	blocked := false
	for i, f := range r.Findings {
		name := fmt.Sprintf("finding %d", i+1)
		if f.ID != "" {
			name = "finding " + f.ID
		}
		switch {
		case f.ID == "":
			return Report{}, fmt.Errorf("%s has no id", name)
		case ids[f.ID]:
			return Report{}, fmt.Errorf("%s: id used twice", name)
		case !slices.Contains([]string{Blocking, Advisory, PreExisting, Rejected}, f.Severity):
			return Report{}, fmt.Errorf("%s: severity %q is not %s, %s, %s or %s", name, f.Severity, Blocking, Advisory, PreExisting, Rejected)
		case f.Title == "":
			return Report{}, fmt.Errorf("%s has no title", name)
		case f.Severity == Blocking && strings.TrimSpace(f.Evidence) == "":
			return Report{}, fmt.Errorf("%s is blocking with no evidence: downgrade or reject it, or give a failing test, command output or a trace through file:line", name)
		case f.Severity == Blocking && capped(blocking, f.Reviewer):
			return Report{}, fmt.Errorf("%s is blocking, but reviewer %s is capped at advisory", name, f.Reviewer)
		}
		ids[f.ID] = true
		blocked = blocked || f.Severity == Blocking
	}
	switch {
	case r.Verdict == ChangesRequested && !blocked:
		return Report{}, errors.New("changes_requested with no blocking finding")
	case r.Verdict == Approved && blocked:
		return Report{}, errors.New("approved with a blocking finding")
	}
	return r, nil
}

// capped reports whether reviewer is one of blocking's reviewers capped at advisory.
func capped(blocking map[string]bool, reviewer string) bool {
	b, ok := blocking[reviewer]
	return ok && !b
}

// ReadFindings reads and validates the findings file at path (ParseFindings). A missing file is
// an fs.ErrNotExist error.
func ReadFindings(path string, blocking bool) (Findings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Findings{}, err
	}
	fs, err := ParseFindings(data, blocking)
	if err != nil {
		return Findings{}, fmt.Errorf("%s: %w", path, err)
	}
	return fs, nil
}

// ReadReport reads and validates the report at path (ParseReport). A missing file is an
// fs.ErrNotExist error.
func ReadReport(path string, blocking map[string]bool) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	r, err := ParseReport(data, blocking)
	if err != nil {
		return Report{}, fmt.Errorf("%s: %w", path, err)
	}
	return r, nil
}

// LoadReport reads job serial's last report (ReportPath), as rotor saved it; ok is false when it
// has none.
func LoadReport(data string, serial int) (r Report, ok bool, err error) {
	path := ReportPath(data, serial)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Report{}, false, nil
	}
	if err != nil {
		return Report{}, false, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return Report{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return r, true, nil
}

// Problem turns a findings or report read error into the reason an agent's output was unusable,
// for its retry prompt and the report.
func Problem(what string, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "no " + what + " written"
	}
	return "invalid " + what + ": " + err.Error()
}
