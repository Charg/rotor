package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeUser writes the user config under a fresh XDG_CONFIG_HOME and returns its path.
func writeUser(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "rotor", "config.toml")
	if body != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestLoadUserMissing(t *testing.T) {
	writeUser(t, "")
	u, err := LoadUser()
	if err != nil || u != (User{}) {
		t.Errorf("got %+v, %v; want the zero value", u, err)
	}
}

func TestLoadUser(t *testing.T) {
	path := writeUser(t, "theme = \"dracula\"\n")
	u, err := LoadUser()
	if err != nil {
		t.Fatal(err)
	}
	if u.Theme != "dracula" || u.Path != path {
		t.Errorf("got %+v, want theme dracula from %s", u, path)
	}
}

func TestLoadUserInvalid(t *testing.T) {
	for name, body := range map[string]string{"toml": "theme = \n", "unknown key": "colour = \"x\"\n"} {
		t.Run(name, func(t *testing.T) {
			path := writeUser(t, body)
			if _, err := LoadUser(); err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("got %v, want an error naming %s", err, path)
			}
		})
	}
}

func TestUserPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if p, err := UserPath(); err != nil || p != "/xdg/rotor/config.toml" {
		t.Errorf("XDG_CONFIG_HOME: got %s, %v", p, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/u")
	if p, err := UserPath(); err != nil || p != "/home/u/.config/rotor/config.toml" {
		t.Errorf("default: got %s, %v", p, err)
	}
}
