package review

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/dispatch"
)

// prompts are the review prompts: frame.md wraps every reviewer's focus, judge.md is the judge's
// prompt, and <name>.md is the focus of each of rotor's default reviewers (config.DefaultReviewers).
//
//go:embed prompts/*.md
var prompts embed.FS

// DefaultFocus is the embedded focus of rotor's default reviewer name; ok is false for any other.
func DefaultFocus(name string) (string, bool) {
	if strings.ContainsAny(name, `/\.`) {
		return "", false
	}
	b, err := prompts.ReadFile("prompts/" + name + ".md")
	if err != nil || name == "frame" || name == Judge {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

// Focus is reviewer r's focus: its checks as a list, its prompt file's text, or the default's
// embedded text.
func Focus(r config.Reviewer) (string, error) {
	switch {
	case len(r.Checks) > 0:
		var b strings.Builder
		b.WriteString("Check that the change keeps each of these, and report each place it doesn't:\n")
		for _, c := range r.Checks {
			b.WriteString("\n- " + strings.TrimSpace(c))
		}
		return b.String(), nil
	case r.Prompt != "":
		b, err := os.ReadFile(r.Prompt)
		if err != nil {
			return "", fmt.Errorf("reviewer %s: %w", r.Name, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	if text, ok := DefaultFocus(r.Name); ok {
		return text, nil
	}
	return "", fmt.Errorf("reviewer %s has no focus: no prompt, no checks, and not one of rotor's defaults", r.Name)
}

// Ticket is one of the job's tickets in a review prompt.
type Ticket struct {
	ID, Title, Path string
}

// Facts are what every review prompt says about the job and the commit under review.
type Facts struct {
	Job   string // the job's serial, 00003
	Title string
	Round int
	// SpecPath and Tickets are the job's spec and tickets, in the main checkout.
	SpecPath string
	Tickets  []Ticket
	// Worktree is the agent's own review worktree, detached at SHA.
	Worktree string
	// JobWorktree is the job's worktree, which the agent must leave alone.
	JobWorktree string
	SHA         string
	// Base is the branch the job merges into; MergeBase the change's merge-base with it.
	Base, MergeBase string
	// Instructions is the project's agent instructions file in Worktree, "" if it has none.
	Instructions string
	// Previous is the previous round's report, "" in round 1.
	Previous string
	// Problem is why the previous launch's output was unusable, for a retry.
	Problem string
	// Repo is the job's repo, named only in a project of several repos ("" otherwise).
	Repo string
}

// PreviousRound is the round the previous report is from.
func (f Facts) PreviousRound() int { return f.Round - 1 }

// FrameData is what the frame (prompts/frame.md) renders a reviewer's prompt from.
type FrameData struct {
	Facts
	Reviewer string
	Focus    string
	// Blocking is false for a reviewer capped at advisory.
	Blocking bool
	// Verdicts are the grading round's verdict files.
	Verdicts []string
	// Findings is where the reviewer writes its findings.
	Findings string
}

// JudgeReviewer is one reviewer in the judge's prompt.
type JudgeReviewer struct {
	Name     string
	Blocking bool
	// Findings is its findings file this round; Failed, with Problem, a reviewer that failed twice.
	Findings string
	Failed   bool
	Problem  string
}

// JudgeData is what the judge's prompt (prompts/judge.md) renders from.
type JudgeData struct {
	Facts
	Reviewers []JudgeReviewer
	// Report is where the judge writes the report.
	Report string
}

func render(name string, data any) (string, error) {
	b, err := prompts.ReadFile("prompts/" + name)
	if err != nil {
		return "", err
	}
	return dispatch.RenderTemplate("review prompt", name, string(b), "", "", data)
}

// RenderReviewer renders a reviewer's prompt: its focus in rotor's frame.
func RenderReviewer(data FrameData) (string, error) { return render("frame.md", data) }

// RenderJudge renders the judge's prompt.
func RenderJudge(data JudgeData) (string, error) { return render("judge.md", data) }

// InstructionsFiles are the agent instructions files a project may keep at its root, in the
// order they are looked for.
var InstructionsFiles = []string{"AGENTS.md", "CLAUDE.md"}

// Instructions is the project's agent instructions file in dir (InstructionsFiles), or "".
func Instructions(dir string) string {
	for _, name := range InstructionsFiles {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}
