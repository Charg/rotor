package job_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/testutil"
)

func TestKeepPrototypes(t *testing.T) {
	dir := t.TempDir()
	f := &job.Job{Dir: dir}
	dest := job.PrototypesPath(f)
	if dest != filepath.Join(dir, "prototypes") {
		t.Fatalf("PrototypesPath = %s", dest)
	}
	content := map[string]string{"README.md": "readme\n", "x/y/a.py": "print(1)\n"}
	read := func(p string) ([]byte, error) {
		if c, ok := content[p]; ok {
			return []byte(c), nil
		}
		return nil, errors.New("no such file " + p)
	}
	testutil.WriteFile(t, dest, "stale.txt", "from an earlier round\n")

	if err := job.KeepPrototypes(f, []string{"README.md", "x/y/a.py"}, read); err != nil {
		t.Fatal(err)
	}
	for p, want := range content {
		if got, err := os.ReadFile(filepath.Join(dest, p)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", p, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "stale.txt")); !os.IsNotExist(err) {
		t.Errorf("an earlier prototype survived: %v", err)
	}

	t.Run("a failed read keeps the earlier prototypes", func(t *testing.T) {
		if err := job.KeepPrototypes(f, []string{"README.md", "missing"}, read); err == nil {
			t.Fatal("want error")
		}
		if _, err := os.Stat(filepath.Join(dest, "x/y/a.py")); err != nil {
			t.Errorf("earlier prototypes lost: %v", err)
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".prototypes-*")); len(leftovers) != 0 {
			t.Errorf("temporary directories left: %v", leftovers)
		}
	})

	t.Run("a path outside the directory is refused", func(t *testing.T) {
		if err := job.KeepPrototypes(f, []string{"../escape"}, read); err == nil {
			t.Fatal("want error")
		}
	})

	t.Run("no files leave no directory", func(t *testing.T) {
		if err := job.KeepPrototypes(f, nil, read); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Errorf("prototypes/ exists with no changed files: %v", err)
		}
	})
}
