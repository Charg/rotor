package setup_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/setup"
	"github.com/Charg/rotor/internal/testutil"
)

// initWith runs init with transcripts for the sessions in have, and --fresh when fresh.
func (e *env) initWith(t *testing.T, fresh bool, have ...string) {
	t.Helper()
	in := &setup.Init{
		Root: e.root, Board: []string{board}, Core: e.core, App: e.app, Out: &e.out, Fresh: fresh,
		Transcript: func(id string) (string, error) {
			if slices.Contains(have, id) {
				return "/claude/projects/home/" + id + ".jsonl", nil
			}
			return "", fmt.Errorf("session %s: %w", id, cost.ErrNoTranscript)
		},
	}
	if err := in.Run(t.Context()); err != nil {
		t.Fatalf("init: %v\n%s", err, e.out.String())
	}
	t.Log("\n" + e.out.String())
}

// argv returns the argv of each rotor terminal started since terminal.run call n, by role.
func (e *env) argv(n int) map[string][]string {
	out := map[string][]string{}
	for _, c := range e.core.CallsTo("terminal.run")[n:] {
		p := c.(hc.RunParams)
		if r := p.Labels[hc.LabelRole]; r != "" {
			out[r] = p.Argv
		}
	}
	return out
}

func (e *env) record(t *testing.T, r, id string) {
	t.Helper()
	if _, err := role.Save(e.root, r, role.Record{Session: id}); err != nil {
		t.Fatal(err)
	}
}

func TestInitResumesInNewTab(t *testing.T) {
	e := newEnv(t)
	e.record(t, hc.RoleMgmt, "s-mgmt")
	e.initWith(t, false, "s-mgmt")
	got := e.argv(0)
	if want := []string{"claude", "--resume", "s-mgmt"}; !slices.Equal(got[hc.RoleMgmt], want) {
		t.Errorf("mgmt argv = %q, want %q", got[hc.RoleMgmt], want)
	}
	if !slices.Equal(got[hc.RolePlanner], []string{"claude"}) {
		t.Errorf("planner argv = %q, want a fresh claude", got[hc.RolePlanner])
	}
	mgmt := e.role(t, hc.RoleMgmt)
	if want := "mgmt: resumed session s-mgmt as " + mgmt.Address + " in tab "; !strings.Contains(e.out.String(), want) {
		t.Errorf("output doesn't say %q:\n%s", want, e.out.String())
	}
}

func TestInitResumesInItsTab(t *testing.T) {
	e := newEnv(t)
	e.init(t)
	e.loseTerminals(t, roleOrder...)
	e.record(t, hc.RoleMgmt, "s-mgmt")
	e.record(t, hc.RolePlanner, "s-plan")
	n := len(e.core.CallsTo("terminal.run"))
	e.out.Reset()
	e.initWith(t, false, "s-mgmt", "s-plan")
	got := e.argv(n)
	for r, id := range map[string]string{hc.RoleMgmt: "s-mgmt", hc.RolePlanner: "s-plan"} {
		if want := []string{"claude", "--resume", id}; !slices.Equal(got[r], want) {
			t.Errorf("%s argv = %q, want %q", r, got[r], want)
		}
		term := e.role(t, r)
		want := r + ": resumed session " + id + " as " + term.Address + " in its tab " + term.Label(app.LabelTab)
		if !strings.Contains(e.out.String(), want) {
			t.Errorf("output doesn't say %q:\n%s", want, e.out.String())
		}
	}
	if !slices.Equal(got[hc.RoleBoard], []string{board}) {
		t.Errorf("board argv = %q", got[hc.RoleBoard])
	}
}

func TestInitStartsFreshWithoutResume(t *testing.T) {
	for name, tc := range map[string]struct {
		toml   string
		record bool
		have   bool
		fresh  bool
		argv   []string
		say    string
	}{
		"no record":          {have: true, argv: []string{"claude"}},
		"transcript gone":    {record: true, argv: []string{"claude"}, say: "mgmt: not resuming session s1: its transcript is gone"},
		"no resume":          {toml: "[mgmt]\ncommand = [\"codex\"]\n", record: true, have: true, argv: []string{"codex"}, say: "mgmt: not resuming session s1: mgmt.resume isn't set"},
		"--fresh":            {record: true, have: true, fresh: true, argv: []string{"claude"}, say: "mgmt: not resuming session s1: --fresh"},
		"empty resume":       {toml: "[mgmt]\nresume = []\n", record: true, have: true, argv: []string{"claude"}, say: "mgmt.resume isn't set"},
		"own resume command": {toml: "[mgmt]\nresume = [\"claude\", \"-r\", \"{session}\", \"--fork-session\"]\n", record: true, have: true, argv: []string{"claude", "-r", "s1", "--fork-session"}, say: "mgmt: resumed session s1 as"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.app.SetUnavailable(true)
			if tc.toml != "" {
				testutil.WriteFile(t, e.root, config.FileName, tc.toml)
			}
			if tc.record {
				e.record(t, hc.RoleMgmt, "s1")
			}
			var have []string
			if tc.have {
				have = []string{"s1"}
			}
			e.initWith(t, tc.fresh, have...)
			if got := e.argv(0)[hc.RoleMgmt]; !slices.Equal(got, tc.argv) {
				t.Errorf("mgmt argv = %q, want %q", got, tc.argv)
			}
			if !strings.Contains(e.out.String(), tc.say) {
				t.Errorf("output doesn't say %q:\n%s", tc.say, e.out.String())
			}
		})
	}
}

func TestInitLeavesLiveRoleAlone(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh=%v", fresh), func(t *testing.T) {
			e := newEnv(t)
			e.init(t)
			mgmt := e.role(t, hc.RoleMgmt)
			e.record(t, hc.RoleMgmt, "s1")
			before := len(e.mutations())
			e.initWith(t, fresh, "s1")
			if got := e.mutations()[before:]; len(got) > 0 {
				t.Errorf("init made changes: %v", got)
			}
			if got := e.role(t, hc.RoleMgmt); got.Address != mgmt.Address {
				t.Errorf("mgmt = %s, want %s kept", got.Address, mgmt.Address)
			}
		})
	}
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestInitExpandsSessionInCommand(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.WriteFile(t, e.root, config.FileName, "[mgmt]\ncommand = [\"claude\", \"--session-id\", \"{session}\"]\n")
	e.init(t)
	for _, r := range []string{hc.RoleMgmt, hc.RolePlanner} {
		got := e.argv(0)[r]
		if len(got) != 3 || got[1] != "--session-id" || !uuidRe.MatchString(got[2]) {
			t.Errorf("%s argv = %q, want a fresh UUID for {session}", r, got)
		}
	}
}
