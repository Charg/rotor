package main

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
)

// rotor goal tick prints a collected tick's log; an uncollected or unknown tick is an error, and
// only a person forks one.
func TestGoalTick(t *testing.T) {
	repo, data := goalProject(t)
	testutil.WriteFile(t, data, "state/director/parser/ticks/0003.json",
		"{\"n\":3,\"state\":\"done\",\"session\":\"s-3\",\"cost\":1.234,\"summary\":\"split the lexer\",\"triggers\":[{\"kind\":\"measure\"}],"+
			"\"actions\":[{\"command\":\"job new\",\"job\":\"00004\",\"reason\":\"the lexer is its own job\"}],\"unreported\":[{\"command\":\"job edit\",\"job\":\"00002\"}]}\n")
	out, _, err := run(t, "-C", repo, "goal", "tick", "parser", "3")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tick 3: done", "triggers:  measure", "cost:      $1.23", "session:   s-3", "summary:   split the lexer",
		"action:    job new 00004: the lexer is its own job", "unreported: job edit 00002"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if _, _, err := run(t, "-C", repo, "goal", "tick", "parser", "4"); err == nil || !strings.Contains(err.Error(), "no collected tick 4") {
		t.Errorf("tick 4: %v", err)
	}
	if _, _, err := run(t, "-C", repo, "goal", "tick", "parser", "x"); err == nil || !strings.Contains(err.Error(), "invalid tick") {
		t.Errorf("tick x: %v", err)
	}
	t.Setenv(role.Env, "mgmt")
	if _, _, err := run(t, "-C", repo, "goal", "tick", "parser", "3", "--fork"); err == nil || !strings.Contains(err.Error(), "only a person") {
		t.Errorf("mgmt fork: %v", err)
	}
}
