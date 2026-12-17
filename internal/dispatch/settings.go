package dispatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/inbox"
	"github.com/Charg/rotor/internal/ticket"
)

// SettingsDir holds each job's worker Claude Code settings, relative to the project's data
// directory: outside the worktree, so the file is never committed.
const SettingsDir = home.State + "/worker-settings"

// SettingsPath is <data>/state/worker-settings/<NNNNN>.json, job id's worker settings.
func SettingsPath(data string, id ticket.ID) string {
	return filepath.Join(data, SettingsDir, fmt.Sprintf("%05d.json", id.Job))
}

// Settings is the subset of Claude Code's settings.json rotor writes for a worker.
type Settings struct {
	Permissions Permissions `json:"permissions"`
	AutoMode    AutoMode    `json:"autoMode"`
	// Hooks maps a hook event (PostToolUse, Stop) to its matcher groups.
	Hooks map[string][]HookGroup `json:"hooks,omitempty"`
}

// HookGroup is one matcher group of a Claude Code hook event.
type HookGroup struct {
	// Matcher picks the tools a PostToolUse group runs for ("*": all); events without tools have none.
	Matcher string        `json:"matcher,omitempty"`
	Hooks   []HookCommand `json:"hooks"`
}

// HookCommand is one command hook.
type HookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// InboxHookArgs are the arguments, after the rotor binary, of the worker's inbox hooks.
const InboxHookArgs = "inbox --hook"

// InboxHooks are the worker's hooks that hand over its inbox (internal/inbox): `<bin> inbox --hook`
// after every tool call and when it tries to end its turn.
func InboxHooks(bin string) map[string][]HookGroup {
	cmd := []HookCommand{{Type: "command", Command: inbox.Quote(bin) + " " + InboxHookArgs}}
	return map[string][]HookGroup{
		inbox.PostToolUse: {{Matcher: "*", Hooks: cmd}},
		inbox.Stop:        {{Hooks: cmd}},
	}
}

// InboxRule allows a worker to read the messages in its job's inbox at dir.
func InboxRule(dir string) string {
	return fmt.Sprintf("Reading the messages in the job's inbox, %s (the files rotor's inbox notes name), and running rotor inbox.", dir)
}

// rotorBin is the rotor binary the worker's hooks run: this process's own executable, by absolute
// path, so the hook doesn't depend on the worker's PATH.
func rotorBin() (string, error) {
	bin, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the rotor binary: %w", err)
	}
	return bin, nil
}

// Permissions selects the worker's permission mode.
type Permissions struct {
	DefaultMode string `json:"defaultMode"`
}

// AutoMode holds prose rules for Claude Code's auto-mode classifier. "$defaults" keeps the built-in
// rules at that position.
type AutoMode struct {
	Allow    []string `json:"allow"`
	HardDeny []string `json:"hard_deny"`
}

// ConcernRule allows an agent to raise concerns into the inbox.
const ConcernRule = `rotor concern "<title>" (with --body-file, --ticket or --touches) to raise a concern into the project's inbox.`

// workerSettings are the settings for a worker on branch in worktree: auto mode, allowed to commit
// and push its own branch, manage its own PR, run the verify commands, the rotor commands rotor
// describes and rotor concern; never to push elsewhere or force-push.
func workerSettings(branch, worktree string, verify []string, rotor string) Settings {
	allow := []string{
		"$defaults",
		fmt.Sprintf("git add, git commit and git push (without any force option or + refspec) of branch %s, run in the worktree %s.", branch, worktree),
		fmt.Sprintf("gh pr create, view, edit, comment and checks for the pull request whose head branch is %s.", branch),
		rotor,
		ConcernRule,
	}
	if len(verify) > 0 {
		allow = append(allow, "Running the project's verify commands in the worktree: "+strings.Join(verify, "; ")+".")
	}
	return Settings{
		Permissions: Permissions{DefaultMode: "auto"},
		AutoMode: AutoMode{
			Allow: allow,
			HardDeny: []string{
				"$defaults",
				fmt.Sprintf("git push of any branch other than %s, including the default branch.", branch),
				"Force-pushing (--force, --force-with-lease, --force-if-includes or a + refspec) or deleting a remote branch.",
				"Merging a pull request (gh pr merge): rotor does that.",
			},
		},
	}
}

// writeSettings writes s to path and returns it.
func writeSettings(path string, s Settings) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
