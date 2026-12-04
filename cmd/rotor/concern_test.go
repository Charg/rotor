package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/ticket"
)

// concernFile reads the inbox's concern n (the inbox is feature 00003 in workProject).
func concernFile(t *testing.T, repo string, n int) *ticket.Ticket {
	t.Helper()
	c, err := ticket.Find(repo, ticket.ID{Feature: 3, Number: n})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConcernRaisedByComesFromTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name             string
		env              map[string]string
		args             []string
		raisedBy, branch string
	}{
		{"feature worker", map[string]string{envFeature: "00001"}, nil, "00001", "feat"},
		{"feature worker on a ticket", map[string]string{envFeature: "00001"}, []string{"--ticket", "02"}, "00001/02", "feat"},
		{"grader", map[string]string{envGrading: "00002/01"}, nil, "00002/01", "two"},
		{"grader repeating its ticket", map[string]string{envGrading: "00002/01"}, []string{"--ticket", "00002/01"}, "00002/01", "two"},
		{"whole-unit grader", map[string]string{envGrading: "00002"}, nil, "00002", "two"},
		{"person", nil, []string{"--ticket", "00002/01"}, "00002/01", ""},
		{"person, no ticket", nil, nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, wt := workProject(t)
			for _, k := range []string{envFeature, envGrading} {
				t.Setenv(k, tc.env[k])
			}
			out, _, err := run(t, append([]string{"-C", wt, "concern", "Flaky lock test"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(out, "concern 00003/01 raised: ") {
				t.Errorf("out = %q", out)
			}
			c := concernFile(t, repo, 1)
			if c.RaisedBy != tc.raisedBy || c.RaisedBranch != tc.branch || c.Status != ticket.Draft || c.Title != "Flaky lock test" {
				t.Errorf("concern raised_by=%q branch=%q status=%s title=%q", c.RaisedBy, c.RaisedBranch, c.Status, c.Title)
			}
		})
	}
}

func TestConcernRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"feature worker naming another feature's ticket", map[string]string{envFeature: "00001"},
			[]string{"x", "--ticket", "00002/01"}, "worker for feature 00001 may not act on ticket 00002/01"},
		{"feature worker naming a missing ticket", map[string]string{envFeature: "00001"},
			[]string{"x", "--ticket", "09"}, "feature 00001: no ticket 09"},
		{"grader naming another ticket", map[string]string{envGrading: "00002/01"},
			[]string{"x", "--ticket", "00002/02"}, "grader for 00002/01 may not raise a concern for ticket 00002/02"},
		{"empty title", nil, []string{" "}, "empty concern title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, wt := workProject(t)
			for _, k := range []string{envFeature, envGrading} {
				t.Setenv(k, tc.env[k])
			}
			_, _, err := run(t, append([]string{"-C", wt, "concern"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if dirs, _ := filepath.Glob(filepath.Join(repo, ".scratch", "inbox-*")); len(dirs) != 0 {
				t.Errorf("inbox created: %v", dirs)
			}
		})
	}
}

func TestConcernBodyTouchesLsAndResolve(t *testing.T) {
	repo, wt := workProject(t)
	for _, k := range []string{envGrading} {
		t.Setenv(k, "")
	}
	t.Setenv(envFeature, "00001")
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("It times out under -race.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", wt, "concern", "Flaky", "--body-file", body, "--touches", "internal/lock/**", "--touches", "cmd/**"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "-C", wt, "concern", "Docs"); err != nil {
		t.Fatal(err)
	}
	c := concernFile(t, repo, 1)
	if !strings.Contains(string(c.Body), "It times out under -race.") || strings.Join(c.Touches, " ") != "internal/lock/** cmd/**" {
		t.Errorf("concern touches %v body %q", c.Touches, c.Body)
	}
	// A worker can't resolve.
	if _, _, err := run(t, "-C", wt, "concern", "resolve", "01", "mine"); err == nil {
		t.Error("worker resolved a concern")
	}

	t.Setenv(envFeature, "")
	out, _, err := run(t, "-C", repo, "concern", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "00003/01  draft   00001      Flaky") || !strings.Contains(out, "00003/02") {
		t.Errorf("ls:\n%s", out)
	}
	out, _, err = run(t, "-C", repo, "concern", "resolve", "00003/01", "Went to feature 00009")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "00003/01: draft → done" {
		t.Errorf("resolve out %q", out)
	}
	if _, _, err := run(t, "-C", repo, "concern", "resolve", "00001/01", "no"); err == nil ||
		!strings.Contains(err.Error(), "00001/01 is not a concern in the inbox") {
		t.Errorf("resolve outside the inbox: %v", err)
	}
	out, _, err = run(t, "-C", repo, "concern", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "00003/01") || !strings.Contains(out, "00003/02") {
		t.Errorf("ls after resolve:\n%s", out)
	}
	// The inbox can't be readied as a feature or ticket by ticket.
	if _, _, err := run(t, "-C", repo, "feature", "ready", "00003"); err == nil {
		t.Error("inbox readied")
	}
	if _, _, err := run(t, "-C", repo, "ticket", "ready", "00003/02"); err == nil {
		t.Error("concern readied")
	}
}
