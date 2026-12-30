package grade_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/testutil"
)

// newTouchesProject is newJobProject with ticket n touching t<n>/**, and its commit adding
// t<n>/file.go.
func newTouchesProject(t *testing.T, maxAttempts int) *fproject {
	t.Helper()
	p := newJobProject(t, maxAttempts)
	for _, tk := range p.job(t).Tickets {
		b, err := os.ReadFile(tk.Path)
		if err != nil {
			t.Fatal(err)
		}
		data := strings.Replace(string(b), "status: done\n", fmt.Sprintf("status: done\ntouches: [\"t%d/**\"]\n", tk.ID.Number), 1)
		if err := os.WriteFile(tk.Path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// commit is the worker committing files on the job's branch with msg.
func (p *fproject) commit(t *testing.T, msg string, files map[string]string) {
	t.Helper()
	testutil.Git(t, p.root, "checkout", "-q", "rotor/00002-feat")
	commit(t, p.root, msg, files)
	testutil.Git(t, p.root, "checkout", "-q", "main")
}

// sendBack02 plays round 1: 01 and 03 satisfied, 02 sent back; then the worker fixes 02 with
// files and submits again.
func (p *fproject) sendBack02(t *testing.T, files map[string]string) {
	t.Helper()
	p.step(t)
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "in-progress 01:done 02:ready 03:done" {
		t.Fatalf("after round 1: %s", got)
	}
	p.commit(t, "fix: two\n\nRotor-Ticket: 00002/02", files)
	p.redo(t, 2)
	p.submit(t)
}

func TestResubmitGradesOnlyTouchedTickets(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n"})

	// Round 2: 01 and 03 keep their verdicts, so the verify gate runs first and no agent grader.
	detail := p.step(t)
	gs := p.graders(t)
	if len(gs) != 1 || gs[0].Address == "" {
		t.Fatalf("graders = %+v, want only the verify gate", gs)
	}
	if want := "00002/01, 00002/03 kept from round 1, verify gate first; grader " + gs[0].Address + " for 00002"; detail != want {
		t.Errorf("detail = %q, want %q", detail, want)
	}
	if rp := p.runParams(t, "00002"); len(rp.Argv) < 4 || !slices.Equal(rp.Argv[1:4], []string{"grade", "verify", "--base"}) {
		t.Errorf("gate runs %q", rp.Argv)
	}
	// A restarted step while the gate runs starts nothing.
	p.gateRunning(t)
	if d := p.step(t); d != "" {
		t.Errorf("step during the gate: %q", d)
	}
	if want := map[int]int{0: 1, 1: 1, 2: 1, 3: 1}; !maps(p.runs(), want) {
		t.Fatalf("runs = %v, want %v", p.runs(), want)
	}

	p.gate(t, verifyPassed)
	detail = p.step(t)
	gs = p.graders(t)
	if len(gs) != 1 || gs[2].Address == "" {
		t.Fatalf("graders = %+v, want only 02's", gs)
	}
	if want := "grader " + gs[2].Address + " for 00002/02; 00002/01, 00002/03 kept from round 1"; detail != want {
		t.Errorf("detail = %q, want %q", detail, want)
	}
	p.answer(t, 2, satisfied)
	p.step(t)
	if got := p.statuses(t); got != "review 01:done 02:done 03:done" {
		t.Errorf("statuses = %s", got)
	}
	if want := map[int]int{0: 1, 1: 1, 2: 2, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v, want %v", p.runs(), want)
	}
	if got := moves(t, p.data); got[len(got)-1] != "grading>review satisfied: 3 tickets (01, 03 kept from round 1), 3/3 criteria met" {
		t.Errorf("last event = %q", got[len(got)-1])
	}
}

func TestResubmitVerifyGateFails(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n"})
	p.step(t)
	p.gate(t, verifyFailed)
	p.step(t)

	if got := p.statuses(t); got != "in-progress 01:done 02:done 03:done" {
		t.Errorf("statuses = %s, want in-progress with no ticket reopened", got)
	}
	if f := p.job(t); f.Attempts != 2 {
		t.Errorf("attempts = %d, want 2", f.Attempts)
	}
	if want := map[int]int{0: 1, 1: 1, 2: 1, 3: 1}; !maps(p.runs(), want) {
		t.Errorf("runs = %v, want no agent grader in round 2", p.runs())
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 2 || !strings.Contains(sent[1], "Verify command `just test` failed") ||
		!strings.Contains(sent[1], "rotor ran the verify commands and one failed") || !strings.Contains(sent[1], "attempt 2/3") {
		t.Errorf("worker got %q, want the verify output as feedback", sent)
	}
	if got := moves(t, p.data); got[len(got)-1] != "grading>in-progress needs revision (verify gate failed, 0/1 criteria met), attempt 2/3" {
		t.Errorf("last event = %q", got[len(got)-1])
	}
	if gs := p.graders(t); len(gs) != 0 {
		t.Errorf("graders left: %+v", gs)
	}

	// The next round keeps 01 and 03 again: the gate runs once more.
	p.commit(t, "fix: two again\n\nRotor-Ticket: 00002/02", map[string]string{"t2/file.go": "fixed again\n"})
	p.submit(t)
	p.step(t)
	if gs := p.graders(t); len(gs) != 1 || gs[0].Address == "" {
		t.Errorf("round 3 graders = %+v, want the verify gate", gs)
	}
}

func TestResubmitTouchingAKeptTicketsFilesRegradesIt(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n", "t1/helper.go": "shared\n"})
	detail := p.step(t)
	if !strings.HasPrefix(detail, "00002/03 kept from round 1, verify gate first;") {
		t.Errorf("detail = %q", detail)
	}
	p.gate(t, verifyPassed)
	p.step(t)
	gs := p.graders(t)
	if len(gs) != 2 || gs[1].Address == "" || gs[2].Address == "" {
		t.Fatalf("graders = %+v, want 01's and 02's", gs)
	}
	p.answer(t, 1, satisfied)
	p.answer(t, 2, satisfied)
	p.step(t)
	if got := moves(t, p.data); got[len(got)-1] != "grading>review satisfied: 3 tickets (03 kept from round 1), 3/3 criteria met" {
		t.Errorf("last event = %q", got[len(got)-1])
	}
}

// With nothing kept, a round starts no verify gate and grades every ticket as before.
func TestResubmitNothingKeptGradesAsBefore(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.sendBack02(t, map[string]string{"t1/a.go": "a\n", "t2/b.go": "b\n", "t3/c.go": "c\n"})
	if runs := p.runs(); runs[0] != 0 {
		t.Fatalf("round 1 started a verify gate: %v", runs)
	}
	p.step(t)
	gs := p.graders(t)
	if len(gs) != 3 || gs[0].Address != "" {
		t.Fatalf("graders = %+v, want one per ticket and no gate", gs)
	}
	for n := 1; n <= 3; n++ {
		p.answer(t, n, satisfied)
	}
	p.step(t)
	if want := map[int]int{1: 2, 2: 2, 3: 2}; !maps(p.runs(), want) {
		t.Errorf("runs = %v, want %v", p.runs(), want)
	}
	if got := moves(t, p.data); got[len(got)-1] != "grading>review satisfied: 3 tickets, 3/3 criteria met" {
		t.Errorf("last event = %q", got[len(got)-1])
	}
}

// setBody replaces ticket n's body, keeping its frontmatter.
func (p *fproject) setBody(t *testing.T, n int, body string) {
	t.Helper()
	tk := p.job(t).Ticket(n)
	b, err := os.ReadFile(tk.Path)
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, filepath.Dir(tk.Path), filepath.Base(tk.Path), strings.TrimSuffix(string(b), string(tk.Body))+body)
}

// A kept verdict stands only under the config it was given under: the grader's command, its prompt
// template and the ticket's text.
func TestResubmitRegradesWhenConfigChanged(t *testing.T) {
	const both = "regrading 00002/01: config changed since round 1; regrading 00002/03: config changed since round 1; "
	for name, tc := range map[string]struct {
		change func(t *testing.T, p *fproject)
		detail string // the start of round 2's first detail
		gated  bool   // a ticket is still kept, so the verify gate goes first
	}{
		"prompt override set": {func(t *testing.T, p *fproject) {
			testutil.WriteFile(t, p.root, "grader.md", "Grade {{.ID}} strictly.")
			p.cfg.Grader.Prompt = "grader.md"
		}, both, false},
		"grader command": {func(_ *testing.T, p *fproject) { p.cfg.Grader.Command = []string{"other-agent"} }, both, false},
		"one ticket's body": {func(t *testing.T, p *fproject) {
			p.setBody(t, 1, "\n# 01\n\n## Acceptance criteria\n- [ ] it works\n- [ ] it is fast\n")
		}, "regrading 00002/01: config changed since round 1; 00002/03 kept from round 1, verify gate first; ", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTouchesProject(t, 3)
			p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n"})
			tc.change(t, p)
			if detail := p.step(t); !strings.HasPrefix(detail, tc.detail) {
				t.Errorf("detail = %q, want it to start %q", detail, tc.detail)
			}
			if d := p.step(t); strings.Contains(d, "config changed") {
				t.Errorf("logged again: %q", d)
			}
			want := map[int]int{1: 2, 2: 2, 3: 2}
			if tc.gated {
				p.gate(t, verifyPassed)
				p.step(t)
				want = map[int]int{0: 1, 1: 2, 2: 2, 3: 1}
			}
			if !maps(p.runs(), want) {
				t.Errorf("runs = %v, want %v", p.runs(), want)
			}
		})
	}
}

// The fingerprint is of what the grader was launched under, not of the config when its verdict was
// collected.
func TestKeptConfigIsTheLaunchs(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.step(t)
	p.setBody(t, 1, "\n# 01\n\nRewritten while its grader ran.\n")
	p.answer(t, 1, satisfied)
	p.answer(t, 2, revise)
	p.answer(t, 3, satisfied)
	p.step(t)
	p.commit(t, "fix: two\n\nRotor-Ticket: 00002/02", map[string]string{"t2/file.go": "fixed\n"})
	p.redo(t, 2)
	p.submit(t)
	if detail := p.step(t); !strings.HasPrefix(detail, "regrading 00002/01: config changed since round 1; 00002/03 kept from round 1") {
		t.Errorf("detail = %q", detail)
	}
}

// A Kept from before fingerprints has none and is kept, whatever the config is now.
func TestKeptWithoutConfigIsKept(t *testing.T) {
	p := newTouchesProject(t, 3)
	p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n"})
	for _, n := range []int{1, 3} {
		k, ok, err := grade.LoadKept(p.data, ftid(n))
		if err != nil || !ok || k.Config == "" {
			t.Fatalf("%02d kept = %+v, %v, %v; want a config", n, k, ok, err)
		}
		k.Config = ""
		b, err := json.Marshal(k)
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFile(t, p.data, fmt.Sprintf("state/graded/00002-%02d.json", n), string(b))
	}
	p.cfg.Grader.Command = []string{"other-agent"}
	if detail := p.step(t); !strings.HasPrefix(detail, "00002/01, 00002/03 kept from round 1, verify gate first;") {
		t.Errorf("detail = %q", detail)
	}
}

func TestFingerprint(t *testing.T) {
	base := grade.Fingerprint([]string{"claude", "--model", "x"}, []string{"prompt"})
	if again := grade.Fingerprint([]string{"claude", "--model", "x"}, []string{"prompt"}); again != base || len(base) != 32 {
		t.Errorf("fingerprints %q and %q, want equal, 32 hex digits", base, again)
	}
	for name, got := range map[string]string{
		"another item":          grade.Fingerprint([]string{"claude", "--model", "y"}, []string{"prompt"}),
		"items split elsewhere": grade.Fingerprint([]string{"claude", "--model"}, []string{"x", "prompt"}),
		"items joined":          grade.Fingerprint([]string{"claude --model x"}, []string{"prompt"}),
		"another order":         grade.Fingerprint([]string{"prompt"}, []string{"claude", "--model", "x"}),
	} {
		if got == base {
			t.Errorf("%s: same fingerprint", name)
		}
	}
}

// The same prompt file content and ticket give the same kept config wherever they live.
func TestKeptConfigIgnoresPaths(t *testing.T) {
	config := func(prompt string) string {
		p := newTouchesProject(t, 3)
		testutil.WriteFile(t, p.root, prompt, "Grade {{.ID}} and write {{.Verdict}}.")
		p.cfg.Grader.Prompt = prompt
		p.sendBack02(t, map[string]string{"t2/file.go": "fixed\n"})
		k, _, err := grade.LoadKept(p.data, ftid(1))
		if err != nil || k.Config == "" {
			t.Fatalf("kept = %+v, %v", k, err)
		}
		return k.Config
	}
	if a, b := config("a.md"), config("prompts/b.md"); a != b {
		t.Errorf("configs %s and %s differ by path", a, b)
	}
}

// runParams returns the last terminal.run of a grader judging grades.
func (p *fproject) runParams(t *testing.T, grades string) hc.RunParams {
	t.Helper()
	for _, c := range slices.Backward(p.core.CallsTo("terminal.run")) {
		if rp := c.(hc.RunParams); rp.Labels[hc.LabelGrades] == grades {
			return rp
		}
	}
	t.Fatalf("no grader for %s started", grades)
	return hc.RunParams{}
}
