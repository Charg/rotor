package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
	"github.com/Charg/rotor/internal/testutil"
)

func TestFeatureAskCommand(t *testing.T) {
	for _, tc := range []struct {
		name, flag, file, other string
	}{
		{"on the spec", "", ".scratch/one-00001/spec.md", ".scratch/one-00001/issues/02-b.md"},
		{"on a ticket", "02", ".scratch/one-00001/issues/02-b.md", ".scratch/one-00001/spec.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, wt := workProject(t)
			t.Setenv(envTicket, "")
			t.Setenv(envFeature, "00001")
			args := []string{"-C", wt, "feature", "ask", "Which lock?"}
			if tc.flag != "" {
				args = append(args, "--ticket", tc.flag)
			}
			out, _, err := run(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(out) != "00001: in-progress → needs-input" {
				t.Errorf("out = %q", out)
			}
			if !strings.HasSuffix(readFile(t, repo, tc.file), "## Question\n\nWhich lock?\n") {
				t.Errorf("%s:\n%s", tc.file, readFile(t, repo, tc.file))
			}
			if strings.Contains(readFile(t, repo, tc.other), "Question") {
				t.Errorf("question also in %s", tc.other)
			}
			if !strings.Contains(readFile(t, repo, ".scratch/one-00001/spec.md"), "status: needs-input") {
				t.Error("feature not needs-input")
			}
		})
	}
}

func TestFeatureAskRefuses(t *testing.T) {
	_, wt := workProject(t)
	t.Setenv(envTicket, "")
	for _, tc := range []struct {
		name, scope string
		args        []string
		want        string
	}{
		{"human", "", []string{"q"}, "worker-only command: $ROTOR_FEATURE is not set"},
		{"another feature's ticket", "00001", []string{"q", "--ticket", "00002/01"}, "worker for feature 00001 may not act on ticket 00002/01"},
		{"empty", "00001", []string{" "}, "empty question"},
		{"no such ticket", "00001", []string{"q", "--ticket", "09"}, "feature 00001: no ticket 09"},
	} {
		t.Setenv(envFeature, tc.scope)
		if _, _, err := run(t, append([]string{"-C", wt, "feature", "ask"}, tc.args...)...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestFeatureAnswerCommand(t *testing.T) {
	repo, wt := workProject(t)
	core := hctest.New()
	term, err := core.Run(t.Context(), hc.RunParams{Name: "w"})
	if err != nil {
		t.Fatal(err)
	}
	_ = core.SetStatus(term.Address, &hc.Status{State: hc.StatusIdle})
	withCore(t, core, nil)
	testutil.WriteFile(t, repo, ".scratch/one-00001/spec.md",
		"---\nstatus: in-progress\nbranch: \"feat\"\nworker: "+term.Address+"\n---\n# One\n")

	t.Setenv(envTicket, "")
	t.Setenv(envFeature, "00001")
	if _, _, err := run(t, "-C", wt, "feature", "ask", "Which lock?", "--ticket", "01"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", wt, "feature", "answer", "00001", "flock"); err == nil || !strings.Contains(err.Error(), "not worker") {
		t.Errorf("worker answered: %v", err)
	}

	t.Setenv(envFeature, "")
	out, _, err := run(t, "-C", repo, "feature", "answer", "1", "Use flock.")
	if err != nil {
		t.Fatal(err)
	}
	if out != "00001: needs-input → in-progress\n  answer relayed to worker "+term.Address+"\n" {
		t.Errorf("out = %q", out)
	}
	if !strings.HasSuffix(readFile(t, repo, ".scratch/one-00001/issues/01-a.md"), "## Answer\n\nUse flock.\n") {
		t.Error("answer not in the ticket")
	}
	if sent := core.Sent(term.Address); len(sent) != 1 || !strings.Contains(sent[0], "Use flock.") {
		t.Errorf("sent %q", sent)
	}
	if _, _, err := run(t, "-C", repo, "feature", "answer", "1", "Again."); err == nil || !strings.Contains(err.Error(), "not needs-input") {
		t.Errorf("answered twice: %v", err)
	}
}
