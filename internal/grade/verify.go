package grade

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/Charg/rotor/internal/job"
)

// TouchesCriterion is the text of a verify-only verdict's touches criterion (job.GradeVerify).
const TouchesCriterion = "changes stay inside touches"

// tailLines is how many of a verify command's last output lines a verdict quotes.
const tailLines = 20

// VerifyCheck is what a verify-only grade (job.GradeVerify) checks: the project's verify
// commands, run in Dir, and the branch's changed files against the job's touches.
type VerifyCheck struct {
	// Dir is the job's worktree.
	Dir string
	// Commands are the verify commands, run in order through sh -c until one fails.
	Commands []string
	// Touches says whether the job declares any touches; Outside are the changed files none of
	// them covers.
	Touches bool
	Outside []string
	// Out, if set, gets each command's name and output as it runs.
	Out io.Writer
}

// LandingVerifyArgs are the arguments, after the rotor binary, of the command that verifies the
// commit an auto-accept of job serial would push, run in its landing worktree with the verdict's
// path in EnvVerdict (merge.Verifier).
func LandingVerifyArgs(serial int) []string {
	return []string{"grade", "verify", "--landing", job.FormatSerial(serial)}
}

// RunVerify runs c's verify commands and returns the verdict: satisfied when every command passes,
// else needs_revision with the failing command and the tail of its output as feedback. Each
// command run is a criterion, met with the tail of its output as evidence; the touches criterion
// is advisory: files outside touches are listed, in the feedback too, but don't fail the verdict.
// A command that can't be started counts as failing.
func RunVerify(ctx context.Context, c VerifyCheck) Verdict {
	v := Verdict{Verdict: Satisfied}
	var feedback []string
	for _, command := range c.Commands {
		out, err := runShell(ctx, c.Dir, command, c.Out)
		tail := lastLines(out, tailLines)
		if err != nil {
			v.Verdict = NeedsRevision
			v.Criteria = append(v.Criteria, Criterion{Text: "`" + command + "` passes", Evidence: err.Error() + "\n" + tail})
			feedback = append(feedback, fmt.Sprintf("Verify command `%s` failed (%v). The last lines of its output:\n\n```\n%s\n```",
				command, err, tail))
			break
		}
		v.Criteria = append(v.Criteria, Criterion{Text: "`" + command + "` passes", Met: true, Evidence: or(tail, "(no output)")})
	}
	if len(c.Commands) == 0 {
		v.Criteria = append(v.Criteria, Criterion{Text: "verify commands pass", Met: true,
			Evidence: "rotor.toml lists no verify commands: nothing to run"})
	}
	touches := Criterion{Text: TouchesCriterion, Advisory: true, Met: true}
	switch {
	case !c.Touches:
		touches.Evidence = "no touches declared: nothing to check against"
	case len(c.Outside) == 0:
		touches.Evidence = "every changed file is inside touches"
	default:
		touches.Met = false
		touches.Evidence = "outside touches: " + strings.Join(c.Outside, ", ")
		feedback = append(feedback, "Warning: these changed files are outside touches (allowed, but list them under "+
			"\"Outside touches\" in $ROTOR_RESULT): "+strings.Join(c.Outside, ", "))
	}
	v.Criteria = append(v.Criteria, touches)
	v.Feedback = strings.Join(feedback, "\n\n")
	return v
}

// runShell runs command through sh -c in dir and returns its combined output, also copied to out.
func runShell(ctx context.Context, dir, command string, out io.Writer) (string, error) {
	if out != nil {
		fmt.Fprintf(out, "==> %s\n", command)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	var buf bytes.Buffer
	var w io.Writer = &buf
	if out != nil {
		w = io.MultiWriter(&buf, out)
	}
	sw := &syncWriter{w: w}
	cmd.Stdout, cmd.Stderr = sw, sw
	err := cmd.Run()
	return buf.String(), err
}

// syncWriter serialises the writes of a command's stdout and stderr.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// lastLines returns the last n lines of s, trimmed.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
