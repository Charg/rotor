package setup_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/role"
	"github.com/Charg/rotor/internal/setup"
	"github.com/Charg/rotor/internal/testutil"
)

// roleEnv returns the ROTOR_ROLE each terminal.run since call n gave a rotor terminal, by role.
func (e *env) roleEnv(n int) map[string]string {
	out := map[string]string{}
	for _, c := range e.core.CallsTo("terminal.run")[n:] {
		p := c.(hc.RunParams)
		if r := p.Labels[hc.LabelRole]; r != "" {
			out[r] = p.Env[role.Env]
		}
	}
	return out
}

func TestInitSetsRoleEnv(t *testing.T) {
	check := func(t *testing.T, got map[string]string) {
		t.Helper()
		want := map[string]string{hc.RoleMgmt: hc.RoleMgmt, hc.RolePlanner: hc.RolePlanner, hc.RoleBoard: ""}
		for r, v := range want {
			if g, ok := got[r]; !ok || g != v {
				t.Errorf("%s: %s = %q (started %v), want %q", r, role.Env, g, ok, v)
			}
		}
	}
	t.Run("new tab", func(t *testing.T) {
		e := newEnv(t)
		e.init(t)
		check(t, e.roleEnv(0))
	})
	t.Run("restarted in its tab", func(t *testing.T) {
		e := newEnv(t)
		e.init(t)
		e.loseTerminals(t, roleOrder...)
		n := len(e.core.CallsTo("terminal.run"))
		e.init(t)
		check(t, e.roleEnv(n))
	})
	t.Run("headless", func(t *testing.T) {
		e := newEnv(t)
		e.app.SetUnavailable(true)
		e.init(t)
		check(t, e.roleEnv(0))
	})
}

func readSettings(t *testing.T, root string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, setup.SettingsPath))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("settings: %v\n%s", err, b)
	}
	return m
}

// sessionStartCommands lists the commands of the settings' SessionStart hooks.
func sessionStartCommands(t *testing.T, m map[string]any) []string {
	t.Helper()
	var out []string
	hooks, _ := m["hooks"].(map[string]any)
	groups, _ := hooks["SessionStart"].([]any)
	for _, g := range groups {
		list, _ := g.(map[string]any)["hooks"].([]any)
		for _, h := range list {
			cmd, _ := h.(map[string]any)["command"].(string)
			out = append(out, cmd)
		}
	}
	return out
}

func TestInitInstallsHook(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	e.init(t)
	m := readSettings(t, e.root)
	if got := sessionStartCommands(t, m); len(got) != 1 || got[0] != board+" role session" {
		t.Errorf("SessionStart commands = %q", got)
	}
	if !strings.Contains(e.out.String(), ".claude/settings.local.json: SessionStart hook added") {
		t.Errorf("output doesn't say the hook was added:\n%s", e.out.String())
	}
	before := e.files(t)[setup.SettingsPath]
	e.out.Reset()
	e.init(t)
	if after := e.files(t)[setup.SettingsPath]; after != before {
		t.Errorf("second run changed the settings:\n%s\n%s", before, after)
	}
	if !strings.Contains(e.out.String(), "SessionStart hook present") {
		t.Errorf("output doesn't say the hook is present:\n%s", e.out.String())
	}
}

func TestInitMergesHook(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.WriteFile(t, e.root, setup.SettingsPath, `{
  "permissions": {"allow": ["Bash(ls)"]},
  "hooks": {
    "SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "echo hi"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "notify"}]}]
  }
}`)
	e.init(t)
	m := readSettings(t, e.root)
	allow, _ := m["permissions"].(map[string]any)["allow"].([]any)
	if len(allow) != 1 || allow[0] != "Bash(ls)" {
		t.Errorf("permissions lost: %v", m["permissions"])
	}
	if stop, _ := m["hooks"].(map[string]any)["Stop"].([]any); len(stop) != 1 {
		t.Errorf("Stop hook lost: %v", m["hooks"])
	}
	got := sessionStartCommands(t, m)
	if len(got) != 2 || got[0] != "echo hi" || got[1] != board+" role session" {
		t.Errorf("SessionStart commands = %q, want the existing one and rotor's", got)
	}
	before := e.files(t)[setup.SettingsPath]
	e.init(t)
	if after := e.files(t)[setup.SettingsPath]; after != before {
		t.Errorf("second run changed the settings:\n%s\n%s", before, after)
	}
}

// After a rotor upgrade the hook names the new binary, and nothing else changes.
func TestInitUpdatesHookPath(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.WriteFile(t, e.root, setup.SettingsPath, `{"model": "opus", "hooks": {"SessionStart": [
  {"hooks": [{"type": "command", "command": "echo hi"}, {"type": "command", "command": "/old/rotor role session", "timeout": 5}]}
]}}`)
	e.init(t)
	m := readSettings(t, e.root)
	if got := sessionStartCommands(t, m); len(got) != 2 || got[0] != "echo hi" || got[1] != board+" role session" {
		t.Errorf("SessionStart commands = %q", got)
	}
	entry := m["hooks"].(map[string]any)["SessionStart"].([]any)[0].(map[string]any)["hooks"].([]any)[1].(map[string]any)
	if entry["timeout"] != float64(5) || m["model"] != "opus" {
		t.Errorf("settings lost keys: %v", m)
	}
	if !strings.Contains(e.out.String(), "SessionStart hook updated") {
		t.Errorf("output doesn't say the hook was updated:\n%s", e.out.String())
	}
}

func TestInitLeavesBrokenSettings(t *testing.T) {
	e := newEnv(t)
	e.app.SetUnavailable(true)
	testutil.WriteFile(t, e.root, setup.SettingsPath, "{oops")
	e.init(t)
	if got := e.files(t)[setup.SettingsPath]; got != "{oops" {
		t.Errorf("settings rewritten: %q", got)
	}
	if !strings.Contains(e.out.String(), "warning") {
		t.Errorf("no warning:\n%s", e.out.String())
	}
}

func TestHookCommandQuotes(t *testing.T) {
	for bin, want := range map[string]string{
		"/usr/bin/rotor": "/usr/bin/rotor role session",
		"/My Apps/rotor": "'/My Apps/rotor' role session",
		"/it's/rotor":    `'/it'\''s/rotor' role session`,
	} {
		if got := setup.HookCommand(bin); got != want {
			t.Errorf("HookCommand(%q) = %q, want %q", bin, got, want)
		}
	}
}
