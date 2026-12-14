package home_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/home"
)

func TestDataDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	if d, err := home.DataDir(); err != nil || d != "/xdg/data/rotor" {
		t.Errorf("XDG_DATA_HOME: got %s, %v", d, err)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/home/u")
	if d, err := home.DataDir(); err != nil || d != "/home/u/.local/share/rotor" {
		t.Errorf("default: got %s, %v", d, err)
	}
	// A relative value is ignored, as the XDG spec says.
	t.Setenv("XDG_DATA_HOME", "rel/data")
	if d, err := home.DataDir(); err != nil || d != "/home/u/.local/share/rotor" {
		t.Errorf("relative XDG_DATA_HOME: got %s, %v", d, err)
	}
}

func TestConfigDir(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg/config")
	if d, err := home.ConfigDir(); err != nil || d != "/xdg/config/rotor" {
		t.Errorf("XDG_CONFIG_HOME: got %s, %v", d, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/u")
	if d, err := home.ConfigDir(); err != nil || d != "/home/u/.config/rotor" {
		t.Errorf("default: got %s, %v", d, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "rel/config")
	if d, err := home.ConfigDir(); err != nil || d != "/home/u/.config/rotor" {
		t.Errorf("relative XDG_CONFIG_HOME: got %s, %v", d, err)
	}
}

func TestProject(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	if d, err := home.Project("web"); err != nil || d != "/xdg/data/rotor/projects/web" {
		t.Errorf("got %s, %v", d, err)
	}
	for _, bad := range []string{"", "..", "a/b", ".x"} {
		if _, err := home.Project(bad); err == nil {
			t.Errorf("Project(%q): want an error", bad)
		}
	}
}

func TestClaim(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data", "web")
	checkout := filepath.Join(base, "web")
	other := filepath.Join(base, "web2")
	for _, d := range []string{checkout, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(checkout, link); err != nil {
		t.Fatal(err)
	}

	if err := home.Claim(dir, checkout); err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if owner, err := home.Owner(dir); err != nil || owner != checkout {
		t.Fatalf("owner = %q, %v", owner, err)
	}
	if err := home.Claim(dir, checkout); err != nil {
		t.Errorf("same checkout: %v", err)
	}
	if err := home.Claim(dir, link); err != nil {
		t.Errorf("same checkout through a symlink: %v", err)
	}
	err := home.Claim(dir, other)
	if err == nil {
		t.Fatal("different checkout: want an error")
	}
	for _, want := range []string{checkout, other, "ROTOR_PROJECT"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q doesn't name %s", err, want)
		}
	}
	if owner, _ := home.Owner(dir); owner != checkout {
		t.Errorf("a refused claim changed the owner to %q", owner)
	}

	// The claiming checkout moved: the one claiming now takes over.
	moved := filepath.Join(base, "web-moved")
	if err := os.Rename(checkout, moved); err != nil {
		t.Fatal(err)
	}
	if err := home.Check(dir, moved); err != nil {
		t.Errorf("Check after a move: %v", err)
	}
	if err := home.Claim(dir, moved); err != nil {
		t.Fatalf("claim after a move: %v", err)
	}
	if owner, err := home.Owner(dir); err != nil || owner != moved {
		t.Errorf("owner after a move = %q, %v; want %s", owner, err, moved)
	}
	if err := home.Claim(dir, other); err == nil {
		t.Error("another checkout after a move: want an error")
	}
}
