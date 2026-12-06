package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SettingsPath is the main checkout's local Claude Code settings, where init installs the
// SessionStart hook that records the mgmt and planner sessions and tells them their role (`rotor
// role session`). It is
// personal (it holds this machine's rotor path), so init keeps it out of git.
var SettingsPath = filepath.Join(".claude", "settings.local.json")

// hookArgs follow the rotor binary in the hook's command.
const hookArgs = " role session"

// HookCommand is the SessionStart hook's command for the rotor binary at bin: run through a
// shell, so the path is quoted when it needs to be.
func HookCommand(bin string) string { return shellQuote(bin) + hookArgs }

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// hook installs the SessionStart hook in SettingsPath, merging it into what the file holds. An
// entry already there is left alone, or has its rotor path updated when it names another binary.
// A file that isn't a JSON object is left alone with a warning.
func (in *Init) hook() error {
	path := filepath.Join(in.Root, SettingsPath)
	want := HookCommand(in.Board[0])
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	settings := map[string]any{}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &settings); err != nil || settings == nil {
			in.say("%s: warning: not a JSON object, so the SessionStart hook that lets init resume mgmt and the planner isn't installed", SettingsPath)
			return nil
		}
	}
	what, ok := mergeHook(settings, want)
	if !ok {
		in.say("%s: warning: its hooks aren't in the expected shape, so the SessionStart hook isn't installed", SettingsPath)
		return nil
	}
	if what == "" {
		in.say("%s: SessionStart hook present", SettingsPath)
		return nil
	}
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	in.say("%s: SessionStart hook %s: records the mgmt and planner sessions so init can resume them, and tells them their role", SettingsPath, what)
	return nil
}

// mergeHook puts the hook command want into settings' hooks.SessionStart. It returns what it did
// ("added", "updated", or "" when the hook was already there) and false when the settings' hooks
// aren't in Claude Code's shape.
func mergeHook(settings map[string]any, want string) (string, bool) {
	hooks, ok := settings["hooks"].(map[string]any)
	if settings["hooks"] == nil {
		hooks, ok = map[string]any{}, true
	}
	if !ok {
		return "", false
	}
	groups, ok := hooks["SessionStart"].([]any)
	if hooks["SessionStart"] == nil {
		groups, ok = nil, true
	}
	if !ok {
		return "", false
	}
	for _, g := range groups {
		group, _ := g.(map[string]any)
		list, _ := group["hooks"].([]any)
		for _, h := range list {
			entry, _ := h.(map[string]any)
			cmd, _ := entry["command"].(string)
			if !strings.HasSuffix(cmd, hookArgs) {
				continue
			}
			if cmd == want {
				return "", true
			}
			entry["command"] = want
			return "updated", true
		}
	}
	groups = append(groups, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": want}}})
	hooks["SessionStart"] = groups
	settings["hooks"] = hooks
	return "added", true
}
