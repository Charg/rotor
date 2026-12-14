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
	want := HookCommand(in.Board[0])
	settings, ok, err := in.readSettings()
	if err != nil {
		return err
	}
	if !ok {
		in.say("%s: warning: not a JSON object, so the SessionStart hook that lets init resume mgmt and the planner isn't installed", SettingsPath)
		return nil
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
	if err := in.writeSettings(settings); err != nil {
		return err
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

// readSettings reads SettingsPath as a JSON object: empty when the file is missing or blank, and
// ok false when it holds something else.
func (in *Init) readSettings() (settings map[string]any, ok bool, err error) {
	b, err := os.ReadFile(filepath.Join(in.Root, SettingsPath))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false, err
	}
	settings = map[string]any{}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &settings); err != nil || settings == nil {
			return nil, false, nil
		}
	}
	return settings, true, nil
}

// writeSettings writes settings to SettingsPath.
func (in *Init) writeSettings(settings map[string]any) error {
	path := filepath.Join(in.Root, SettingsPath)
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
	return nil
}

// access lists the project's data directory, and a project's other repos, in SettingsPath's
// permissions.additionalDirectories,
// so mgmt and the planner, Claude Code sessions in the main checkout, can read and write the jobs
// there. It keeps the entries already listed and writes only when it adds the directory. A file
// that isn't a JSON object, or whose permissions aren't in Claude Code's shape, is left alone with
// a warning.
func (in *Init) access() error {
	for _, dir := range append([]string{in.data}, in.repos...) {
		if err := in.allow(dir); err != nil {
			return err
		}
	}
	return nil
}

// allow lists dir in SettingsPath's permissions.additionalDirectories (access).
func (in *Init) allow(dir string) error {
	what := "work on the jobs there"
	if dir != in.data {
		what = "read the project's repo there"
	}
	settings, ok, err := in.readSettings()
	if err != nil {
		return err
	}
	if !ok {
		in.say("%s: warning: not a JSON object, so mgmt and the planner aren't given access to %s", SettingsPath, dir)
		return nil
	}
	added, ok := mergeDir(settings, dir)
	switch {
	case !ok:
		in.say("%s: warning: its permissions aren't in the expected shape, so mgmt and the planner aren't given access to %s", SettingsPath, dir)
		return nil
	case !added:
		in.say("%s: access to %s present", SettingsPath, dir)
		return nil
	}
	if err := in.writeSettings(settings); err != nil {
		return err
	}
	in.say("%s: added %s to permissions.additionalDirectories: mgmt and the planner %s", SettingsPath, dir, what)
	return nil
}

// mergeDir adds dir to settings' permissions.additionalDirectories. It returns whether it added
// it (false when listed already) and false when the permissions aren't in Claude Code's shape.
func mergeDir(settings map[string]any, dir string) (added, ok bool) {
	perms, ok := settings["permissions"].(map[string]any)
	if settings["permissions"] == nil {
		perms, ok = map[string]any{}, true
	}
	if !ok {
		return false, false
	}
	dirs, ok := perms["additionalDirectories"].([]any)
	if perms["additionalDirectories"] == nil {
		dirs, ok = nil, true
	}
	if !ok {
		return false, false
	}
	for _, d := range dirs {
		if s, _ := d.(string); filepath.Clean(s) == filepath.Clean(dir) {
			return false, true
		}
	}
	perms["additionalDirectories"] = append(dirs, dir)
	settings["permissions"] = perms
	return true, true
}
