package config_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/testutil"
)

// reviewers lists rs as "name:blocking:command".
func reviewers(rs []config.Reviewer) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		b := "advisory"
		if r.Blocking {
			b = "blocking"
		}
		out[i] = r.Name + ":" + b + ":" + strings.Join(r.Command, " ")
	}
	return out
}

func TestReviewDefaults(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, "[grader]\ncommand = [\"grader-agent\", \"--model\", \"x\"]\n")
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Review.Enabled || !cfg.Review.Isolate || cfg.MaxReviewRounds != 2 {
		t.Errorf("review = %+v, max_review_rounds %d; want enabled, isolated, 2", cfg.Review, cfg.MaxReviewRounds)
	}
	want := []string{
		"correctness:blocking:grader-agent --model x",
		"security:blocking:grader-agent --model x",
		"tests:blocking:grader-agent --model x",
		"design:blocking:grader-agent --model x",
		"performance:advisory:grader-agent --model x",
	}
	if got := reviewers(cfg.Reviewers()); !slices.Equal(got, want) {
		t.Errorf("reviewers = %q, want %q", got, want)
	}
	for _, r := range cfg.Reviewers() {
		if !r.Default || r.Prompt != "" || r.Checks != nil {
			t.Errorf("default reviewer %s = %+v, want no prompt or checks", r.Name, r)
		}
	}
	if got := strings.Join(cfg.JudgeCommand(), " "); got != "grader-agent --model x" {
		t.Errorf("judge command = %q, want the grader's", got)
	}
}

func TestReviewCommands(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
[review]
command = ["review-agent"]

[review.judge]
command = ["judge-agent"]

[[reviewer]]
name = "tests"
command = ["tests-agent"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"correctness:blocking:review-agent",
		"security:blocking:review-agent",
		"tests:blocking:tests-agent",
		"design:blocking:review-agent",
		"performance:advisory:review-agent",
	}
	if got := reviewers(cfg.Reviewers()); !slices.Equal(got, want) {
		t.Errorf("reviewers = %q, want %q", got, want)
	}
	if got := strings.Join(cfg.JudgeCommand(), " "); got != "judge-agent" {
		t.Errorf("judge command = %q", got)
	}

	testutil.WriteFile(t, root, config.FileName, "[review]\ncommand = [\"review-agent\"]\n")
	if cfg, err = config.Load(root); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.JudgeCommand(), " "); got != "review-agent" {
		t.Errorf("judge command = %q, want [review] command", got)
	}
}

func TestReviewersReplaceAndAdd(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, "docs/review/security.md", "Look for secrets.\n")
	testutil.WriteFile(t, root, config.FileName, `
[review]
enabled = false
isolate = false

[[reviewer]]
name = "rotor-invariants"
checks = ["Reconciler steps are idempotent", "plan stays pure"]

[[reviewer]]
name = "security"
prompt = "docs/review/security.md"
blocking = false

[[reviewer]]
name = "performance"
enabled = false
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Review.Enabled || cfg.Review.Isolate {
		t.Errorf("review = %+v, want disabled and shared", cfg.Review)
	}
	rs := cfg.Reviewers()
	want := []string{
		"correctness:blocking:claude",
		"security:advisory:claude",
		"tests:blocking:claude",
		"design:blocking:claude",
		"rotor-invariants:blocking:claude",
	}
	if got := reviewers(rs); !slices.Equal(got, want) {
		t.Fatalf("reviewers = %q, want %q", got, want)
	}
	if sec := rs[1]; sec.Prompt != filepath.Join(root, "docs/review/security.md") || sec.Checks != nil {
		t.Errorf("security = %+v, want the project's prompt file", sec)
	}
	if inv := rs[4]; inv.Default || inv.Prompt != "" || len(inv.Checks) != 2 {
		t.Errorf("rotor-invariants = %+v, want its checks", inv)
	}
}

func TestReviewerWhen(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, config.FileName, `
[[reviewer]]
name = "docs"
checks = ["docs match"]
when = ["docs/**", "README.md"]

[[reviewer]]
name = "security"
when = ["internal/auth/**"]
`)
	cfg, err := config.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	rs := cfg.Reviewers()
	when := map[string][]string{}
	for _, r := range rs {
		when[r.Name] = r.When
	}
	if !slices.Equal(when["docs"], []string{"docs/**", "README.md"}) || !slices.Equal(when["security"], []string{"internal/auth/**"}) || when["tests"] != nil {
		t.Errorf("when = %v", when)
	}
	if sec := rs[1]; sec.Name != "security" || !sec.Default || sec.Prompt != "" || sec.Checks != nil {
		t.Errorf("security = %+v, want the default's focus kept", sec)
	}
}

func TestReviewerApplies(t *testing.T) {
	docs := []string{"docs/**", "README.md"}
	for name, tc := range map[string]struct {
		when, changed []string
		want          bool
	}{
		"no when":             {nil, []string{"x.go"}, true},
		"no when, empty diff": {nil, []string{}, true},
		"unknown diff":        {docs, nil, true},
		"empty diff":          {docs, []string{}, false},
		"a match":             {docs, []string{"x.go", "docs/a/b.md"}, true},
		"the second glob":     {docs, []string{"README.md"}, true},
		"no match":            {docs, []string{"x.go", "internal/docs/a.md"}, false},
	} {
		if got := (config.Reviewer{When: tc.when}).Applies(tc.changed); got != tc.want {
			t.Errorf("%s: Applies = %v, want %v", name, got, tc.want)
		}
	}
}

func TestReviewErrors(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"duplicate names": {
			body: "[[reviewer]]\nname = \"x\"\nchecks = [\"a\"]\n[[reviewer]]\nname = \"x\"\nchecks = [\"b\"]\n",
			want: `reviewer "x": defined twice`,
		},
		"both prompt and checks": {
			body: "[[reviewer]]\nname = \"x\"\nchecks = [\"a\"]\nprompt = \"x.md\"\n",
			want: `reviewer "x": has both prompt and checks`,
		},
		"neither prompt nor checks": {
			body: "[[reviewer]]\nname = \"x\"\n",
			want: `reviewer "x": needs prompt (a file) or checks (a list)`,
		},
		"missing prompt file": {
			body: "[[reviewer]]\nname = \"x\"\nprompt = \"docs/nope.md\"\n",
			want: `reviewer "x": prompt docs/nope.md: no such file`,
		},
		"named judge": {
			body: "[[reviewer]]\nname = \"judge\"\nchecks = [\"a\"]\n",
			want: `reviewer "judge": the name is reserved for the judge`,
		},
		"bad name": {
			body: "[[reviewer]]\nname = \"../x\"\nchecks = [\"a\"]\n",
			want: `reviewer "../x": name must match`,
		},
		"no name": {
			body: "[[reviewer]]\nchecks = [\"a\"]\n",
			want: "reviewer 1: must have a name",
		},
		"bad when glob": {
			body: "[[reviewer]]\nname = \"security\"\nwhen = [\"internal/[\"]\n",
			want: `reviewer "security": when "internal/["`,
		},
		"zero review rounds": {
			body: "max_review_rounds = 0\n",
			want: "max_review_rounds 0: must be at least 1",
		},
		"unknown reviewer key": {
			body: "[[reviewer]]\nname = \"x\"\nchecks = [\"a\"]\nseverity = \"high\"\n",
			want: "unknown keys: reviewer.severity",
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			testutil.WriteFile(t, root, config.FileName, tc.body)
			_, err := config.Load(root)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}
