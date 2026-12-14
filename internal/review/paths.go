// Package review is the code review stage: a reviewed kind's satisfied job (job.Playbook.Reviewed)
// waits in ticket.Review while specialist reviewers judge the whole change, each in a worktree of
// its own, and a judge dedupes and verifies their findings into the round's report. An approved
// report moves the job on to merging; changes requested send it back to its worker.
//
// The reviewers' focus comes from rotor.toml (config.Reviewers): rotor's five defaults, embedded
// under prompts/, or a project's own prompt file or checks. rotor wraps every focus in its own
// frame (prompts/frame.md) and writes the judge's prompt (prompts/judge.md); projects change
// neither.
package review

import (
	"fmt"
	"path/filepath"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/home"
)

// Directories under the main checkout.
const (
	// FindingsDir holds the live files reviewers and the judge write: removed at the next launch.
	FindingsDir = home.State + "/findings"
	// ReportDir holds each job's last report.
	ReportDir = home.State + "/reports"
	// RoundDir keeps every round's findings and report for good, reap included.
	RoundDir = home.State + "/reviews"
	// RecordDir holds the reviewer and judge records.
	RecordDir = home.State + "/reviewers"
)

// Judge is the name the judge's records and files go by; no reviewer may take it
// (config.JudgeName).
const Judge = config.JudgeName

// FindingsPath is <data>/state/findings/<NNNNN>-<name>.json, where reviewer name (or the judge,
// for its report) writes this launch's output.
func FindingsPath(data string, serial int, name string) string {
	return filepath.Join(data, FindingsDir, fmt.Sprintf("%05d-%s.json", serial, name))
}

// ReportPath is <data>/state/reports/<NNNNN>.json, job serial's last report.
func ReportPath(data string, serial int) string {
	return filepath.Join(data, ReportDir, fmt.Sprintf("%05d.json", serial))
}

// RoundPath is <data>/state/reviews/<NNNNN>-<name>.r<round>.json: reviewer name's findings in
// review round, or the judge's report. It is never removed.
func RoundPath(data string, serial int, name string, round int) string {
	return filepath.Join(data, RoundDir, fmt.Sprintf("%05d-%s.r%d.json", serial, name, round))
}

// RecordPath is <data>/state/reviewers/<NNNNN>-<name>.json, the record of reviewer name (or the
// judge) of job serial.
func RecordPath(data string, serial int, name string) string {
	return filepath.Join(data, RecordDir, fmt.Sprintf("%05d-%s.json", serial, name))
}
