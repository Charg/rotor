package dispatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/ticket"
)

// SettingsFile is the worker's Claude Code settings, relative to its worktree. .rotor/ is rotor's
// gitignored runtime directory, so the file is never committed.
const SettingsFile = ticket.RotorDir + "/worker-settings.json"

// Settings is the subset of Claude Code's settings.json rotor writes for a worker.
type Settings struct {
	Permissions Permissions `json:"permissions"`
	AutoMode    AutoMode    `json:"autoMode"`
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

// WorkerSettings returns the settings for a worker on branch in worktree: auto mode, allowed to
// commit and push its own branch, manage its own PR, run the verify commands, ask or submit its
// own ticket and raise concerns; never to push elsewhere or force-push.
func WorkerSettings(id ticket.ID, branch, worktree string, verify []string) Settings {
	return workerSettings(branch, worktree, verify, fmt.Sprintf("rotor ticket ask and rotor ticket submit for ticket %s.", id))
}

// ConcernRule allows an agent to raise concerns into the inbox.
const ConcernRule = `rotor concern "<title>" (with --body-file, --ticket or --touches) to raise a concern into the project's inbox.`

// workerSettings are a worker's settings, with rotor the rule for the rotor commands it may run.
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

// writeSettings writes s to worktree/SettingsFile and returns its absolute path.
func writeSettings(worktree string, s Settings) (string, error) {
	path := filepath.Join(worktree, SettingsFile)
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
