package action

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// writeTicks gives goal parser a collected tick 3 (session s-3) and an uncollected record of tick 4
// (session s-4).
func writeTicks(t *testing.T, data string) {
	t.Helper()
	testutil.WriteFile(t, data, "goals/parser/goal.md", "---\nstatus: active\n---\n# parser\n")
	testutil.WriteFile(t, data, "state/director/parser/ticks/0003.json", "{\"n\":3,\"state\":\"done\",\"session\":\"s-3\",\"summary\":\"did it\"}\n")
	testutil.WriteFile(t, data, "state/director/parser/tick.json", "{\"n\":4,\"triggers\":[],\"since\":\"2026-01-02T10:00:00Z\",\"started\":\"2026-01-02T10:00:00Z\",\"session\":\"s-4\"}\n")
}

// A tick's session is its log's, else, while it runs, its record's; a tick with neither is an error.
func TestTickSession(t *testing.T) {
	data := t.TempDir()
	writeTicks(t, data)
	l, err := GoalTick(data, "parser", 3)
	if err != nil || l.Summary != "did it" {
		t.Errorf("GoalTick = %+v, %v", l, err)
	}
	if _, err := GoalTick(data, "parser", 4); err == nil || !strings.Contains(err.Error(), "no collected tick 4") {
		t.Errorf("uncollected GoalTick: %v", err)
	}
	for n, want := range map[int]string{3: "s-3", 4: "s-4"} {
		if s, err := TickSession(data, "parser", n); err != nil || s != want {
			t.Errorf("TickSession(%d) = %q, %v; want %s", n, s, err, want)
		}
	}
	if _, err := TickSession(data, "parser", 2); err == nil {
		t.Error("tick 2 has a session")
	}
}

// TickTranscript renders the tick's session's transcript.
func TestTickTranscript(t *testing.T) {
	data := t.TempDir()
	writeTicks(t, data)
	path := filepath.Join(t.TempDir(), "s-3.jsonl")
	if err := os.WriteFile(path, []byte("{\"type\":\"user\",\"message\":{\"content\":\"tick 3\"}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	err := TickTranscript(data, "parser", 3, func(id string) (string, error) {
		if id != "s-3" {
			t.Errorf("found %s", id)
		}
		return path, nil
	}, &b)
	if err != nil || !strings.Contains(b.String(), "> tick 3") {
		t.Errorf("transcript %q, %v", b.String(), err)
	}
}

// ForkTick resumes the tick's session as a fork in a tab of its own, labelled with the goal and
// tick, never a director, and logs its start note on the goal's key so its cost counts.
func TestForkTick(t *testing.T) {
	e := newShapeEnv(t)
	writeTicks(t, e.data)
	if _, err := ForkTick(t.Context(), e.s, ticket.Human, "parser", 3); err == nil || !strings.Contains(err.Error(), "session s-3") {
		t.Fatalf("fork with no transcript: %v", err)
	}
	e.have = []string{"s-3"}
	res, err := ForkTick(t.Context(), e.s, ticket.Human, "parser", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Tab == "" || res.Terminal == "" || res.From != "s-3" || res.Session == "" || res.Session == "s-3" {
		t.Errorf("result %+v", res)
	}
	var p hc.RunParams
	for _, c := range e.core.CallsTo("terminal.run") {
		if q := c.(hc.RunParams); q.Labels[hc.LabelRole] == hc.RoleFork {
			p = q
		}
	}
	if !slices.Equal(p.Argv, []string{"claude", "--resume", "s-3", "--fork-session", "--session-id", res.Session}) || p.Cwd != "/src/proj" {
		t.Errorf("argv %v in %s", p.Argv, p.Cwd)
	}
	for k, v := range map[string]string{hc.LabelProject: "proj", hc.LabelGoal: "parser", hc.LabelTick: "3"} {
		if p.Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, p.Labels[k], v)
		}
	}
	if _, ok := p.Env[role.Env]; ok && p.Env[role.Env] != "" {
		t.Errorf("fork sets %s=%s", role.Env, p.Env[role.Env])
	}
	evs, err := events.Read(e.data)
	if err != nil {
		t.Fatal(err)
	}
	refs := cost.GoalRefs(evs, "parser")
	if len(refs) != 1 || refs[0].Session != res.Session || refs[0].Subject != cost.SubjectFork || refs[0].Round != 3 {
		t.Errorf("goal refs %+v; want the fork's session", refs)
	}
	if !strings.Contains(res.String(), "forked tick 3 of goal parser") {
		t.Errorf("String() = %q", res.String())
	}
}
