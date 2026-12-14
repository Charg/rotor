package home

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCheckMigrated(t *testing.T) {
	root := t.TempDir()
	if err := CheckMigrated(root); err != nil {
		t.Fatalf("no legacy dirs: %v", err)
	}
	// Empty job directories, and files in .scratch/ that aren't jobs, aren't rotor's to move.
	if err := os.MkdirAll(filepath.Join(root, LegacyJobs, "empty-00002"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, LegacyJobs, "notes.md"), "a plan")
	writeFile(t, filepath.Join(root, LegacyJobs, "plans", "x.md"), "another")
	if err := CheckMigrated(root); err != nil {
		t.Fatalf("notes in .scratch: %v", err)
	}
	writeFile(t, filepath.Join(root, LegacyState, "events.jsonl"), "{}\n")
	err := CheckMigrated(root)
	if err == nil || !strings.Contains(err.Error(), "rotor migrate") || !strings.Contains(err.Error(), LegacyState+"/") ||
		strings.Contains(err.Error(), LegacyJobs+"/") {
		t.Fatalf("err = %v", err)
	}
	writeFile(t, filepath.Join(root, LegacyJobs, "f-00001", "spec.md"), "spec")
	if err := CheckMigrated(root); err == nil || !strings.Contains(err.Error(), "jobs in .scratch/ (f-00001) and rotor's state in .rotor/") {
		t.Fatalf("err = %v", err)
	}
}

func TestMigrate(t *testing.T) {
	root, data := t.TempDir(), filepath.Join(t.TempDir(), "proj")
	writeFile(t, filepath.Join(root, LegacyJobs, "f-00001", "spec.md"), "spec")
	writeFile(t, filepath.Join(root, LegacyJobs, "f-00001", "issues", "01-a.md"), "ticket")
	writeFile(t, filepath.Join(root, LegacyState, "events.jsonl"), "events")
	// A watcher may have made empty targets already.
	if err := os.MkdirAll(filepath.Join(data, State, "verdicts"), 0o755); err != nil {
		t.Fatal(err)
	}
	moves, err := Migrate(root, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(moves) != 2 || moves[0].To != filepath.Join(data, Jobs, "f-00001") || moves[1].To != filepath.Join(data, State) {
		t.Errorf("moves = %+v", moves)
	}
	for path, want := range map[string]string{
		filepath.Join(data, Jobs, "f-00001", "spec.md"):           "spec",
		filepath.Join(data, Jobs, "f-00001", "issues", "01-a.md"): "ticket",
		filepath.Join(data, State, "events.jsonl"):                "events",
	} {
		if got := readFile(t, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	for _, d := range []string{LegacyJobs, LegacyState} {
		if _, err := os.Stat(filepath.Join(root, d)); !os.IsNotExist(err) {
			t.Errorf("%s still there: %v", d, err)
		}
	}
	if owner, err := Owner(data); err != nil || owner != root {
		t.Errorf("owner = %q, %v; want %s", owner, err, root)
	}
	if err := CheckMigrated(root); err != nil {
		t.Errorf("after migrate: %v", err)
	}
	// Again: nothing to move.
	if moves, err := Migrate(root, data); err != nil || len(moves) != 0 {
		t.Errorf("second Migrate = %+v, %v", moves, err)
	}
	// A note written in .scratch/ after migrating locks nothing out, and migrate leaves it.
	writeFile(t, filepath.Join(root, LegacyJobs, "notes.md"), "a plan")
	if err := CheckMigrated(root); err != nil {
		t.Errorf("a note after migrate: %v", err)
	}
	if moves, err := Migrate(root, data); err != nil || len(moves) != 0 {
		t.Errorf("Migrate with a note = %+v, %v", moves, err)
	}
	if got := readFile(t, filepath.Join(root, LegacyJobs, "notes.md")); got != "a plan" {
		t.Errorf("note = %q", got)
	}
}

// Files in .scratch/ that aren't jobs stay there, and aren't moved into jobs/.
func TestMigrateLeavesNotes(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(root, LegacyJobs, "f-00001", "spec.md"), "spec")
	writeFile(t, filepath.Join(root, LegacyJobs, "notes.md"), "a plan")
	moves, err := Migrate(root, data)
	if err != nil || len(moves) != 1 {
		t.Fatalf("Migrate = %+v, %v", moves, err)
	}
	if got := readFile(t, filepath.Join(root, LegacyJobs, "notes.md")); got != "a plan" {
		t.Errorf("note = %q", got)
	}
	if _, err := os.Stat(filepath.Join(data, Jobs, "notes.md")); !os.IsNotExist(err) {
		t.Errorf("the note moved into jobs/: %v", err)
	}
}

func TestMigrateRefusesNonEmptyTarget(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(root, LegacyJobs, "f-00001", "spec.md"), "spec")
	writeFile(t, filepath.Join(root, LegacyState, "events.jsonl"), "events")
	writeFile(t, filepath.Join(data, State, "app.json"), "{}")
	_, err := Migrate(root, data)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(data, State)) || !strings.Contains(err.Error(), "$"+ProjectEnv) ||
		!strings.Contains(err.Error(), filepath.Join(root, LegacyState)) || !strings.Contains(err.Error(), "remove them") {
		t.Fatalf("err = %v", err)
	}
	// Nothing changed: the legacy directories, the target and no claim.
	if got := readFile(t, filepath.Join(root, LegacyJobs, "f-00001", "spec.md")); got != "spec" {
		t.Errorf("spec = %q", got)
	}
	if _, err := os.Stat(filepath.Join(data, Jobs)); !os.IsNotExist(err) {
		t.Errorf("jobs/ made: %v", err)
	}
	if owner, _ := Owner(data); owner != "" {
		t.Errorf("claimed for %q", owner)
	}
}

func TestMigrateRefusesClaimedData(t *testing.T) {
	root, data := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(root, LegacyState, "events.jsonl"), "events")
	other := t.TempDir()
	if err := Claim(data, other); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(root, data); err == nil || !strings.Contains(err.Error(), other) {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, filepath.Join(root, LegacyState, "events.jsonl")); got != "events" {
		t.Errorf("events = %q", got)
	}
}

// Across filesystems Migrate copies: copyTree keeps files, modes, nested directories and links.
func TestCopyTree(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "to")
	writeFile(t, filepath.Join(from, "a", "b.txt"), "b")
	if err := os.WriteFile(filepath.Join(from, "x.sh"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a/b.txt", filepath.Join(from, "link")); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(from, to); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(to, "a", "b.txt")); got != "b" {
		t.Errorf("b = %q", got)
	}
	if st, err := os.Stat(filepath.Join(to, "x.sh")); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("x.sh: %v, %v", st, err)
	}
	if target, err := os.Readlink(filepath.Join(to, "link")); err != nil || target != "a/b.txt" {
		t.Errorf("link = %q, %v", target, err)
	}
}

func TestCheck(t *testing.T) {
	data, root := t.TempDir(), t.TempDir()
	if err := Check(data, root); err != nil {
		t.Fatalf("unclaimed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, CheckoutFile)); !os.IsNotExist(err) {
		t.Errorf("Check wrote the claim: %v", err)
	}
	other := t.TempDir()
	if err := Claim(data, other); err != nil {
		t.Fatal(err)
	}
	if err := Check(data, root); err == nil || !strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), root) {
		t.Errorf("err = %v", err)
	}
}
