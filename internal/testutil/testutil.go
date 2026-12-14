// Package testutil holds helpers shared by rotor's tests.
package testutil

import (
	"github.com/Charg/rotor/internal/home"

	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Git runs git in dir with a fixed identity and fails the test on error. It returns trimmed stdout.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=rotor-test", "GIT_AUTHOR_EMAIL=rotor@example.invalid",
		"GIT_COMMITTER_NAME=rotor-test", "GIT_COMMITTER_EMAIL=rotor@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// GitRepo creates a repository with one commit on main and returns its absolute, symlink-free path.
// It also points $XDG_DATA_HOME at a fresh directory (DataHome), so the data directory a project
// in the repository gets (config.Config.Data) is the test's own.
func GitRepo(t testing.TB) string {
	t.Helper()
	DataHome(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "init", "-q", "-b", "main")
	Git(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

// dataHomes holds each running top-level test's data home, so a test that creates several
// repositories, or a subtest of one, keeps one.
var dataHomes sync.Map

// DataHome points $XDG_DATA_HOME at a fresh temporary directory for the rest of the test, so
// nothing the test does reaches the user's own data directory, and clears $ROTOR_PROJECT. It
// returns the directory. Every call in one
// top-level test (its subtests included) returns the same directory.
func DataHome(t testing.TB) string {
	t.Helper()
	top, _, _ := strings.Cut(t.Name(), "/")
	if dir, ok := dataHomes.Load(top); ok {
		return dir.(string)
	}
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	// The config home too, so no project.toml of the user's (config.LoadProject) is found.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	// Workers run the tests with $ROTOR_PROJECT set when their project uses it: a test's project
	// is named by its own config, unless the test sets one after this.
	t.Setenv(home.ProjectEnv, "")
	dataHomes.Store(top, dir)
	t.Cleanup(func() { dataHomes.Delete(top) })
	return dir
}

// Mkdir creates the directory root/parts... and returns it.
func Mkdir(t testing.TB, root string, parts ...string) string {
	t.Helper()
	dir := filepath.Join(append([]string{root}, parts...)...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// WriteFile writes content to root/rel, creating parent directories.
func WriteFile(t testing.TB, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
