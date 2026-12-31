package proposal_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/proposal"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// validSet writes three proposals, P2 after P1 and P3 after both, in a worker's dir for 00087.
func validSet(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state", "proposals", "00087")
	writeFile(t, dir, "P1-parser.md", "---\nkind: feature\ntitle: Split the parser\ntouches: [\"internal/parse/**\"]\n---\n\nWhy.\n")
	writeFile(t, dir, "P2-fix-crash.md", "---\nkind: bug\ntitle: Fix the crash\nafter: [P1]\n---\n\nBody.\n")
	writeFile(t, dir, "P10-more.md", "---\nkind: spike\ntitle: Ask more\nrepo: web\nafter: [P1, P2]\n---\n")
	return dir
}

func TestCheckValid(t *testing.T) {
	dir := validSet(t)
	if err := proposal.Check(dir, []string{"api", "web"}); err != nil {
		t.Fatal(err)
	}
	ps, err := proposal.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range ps {
		ids = append(ids, p.ID.String())
	}
	if got := strings.Join(ids, " "); got != "00087/P1 00087/P2 00087/P10" {
		t.Errorf("ids = %s", got)
	}
	if p := ps[2]; p.Kind != "spike" || p.Repo != "web" || len(p.After) != 2 || p.After[1] != 2 || p.Slug != "more" {
		t.Errorf("P10 = %+v", p)
	}
}

func TestCheckEmpty(t *testing.T) {
	if err := proposal.Check(filepath.Join(t.TempDir(), "missing"), nil); err != nil {
		t.Errorf("missing dir: %v", err)
	}
	if err := proposal.Check(t.TempDir(), nil); err != nil {
		t.Errorf("empty dir: %v", err)
	}
}

func TestCheckProblems(t *testing.T) {
	for _, tc := range []struct {
		name, file, content, want string
	}{
		{"bad kind", "P4-x.md", "---\nkind: epic\ntitle: X\n---\n", `P4-x.md: kind "epic": want one of feature, bug, chore, spike`},
		{"inbox kind", "P4-x.md", "---\nkind: inbox\ntitle: X\n---\n", `P4-x.md: kind "inbox"`},
		{"unknown repo", "P4-x.md", "---\ntitle: X\nrepo: mobile\n---\n", `P4-x.md: repo "mobile"`},
		{"dangling after", "P4-x.md", "---\ntitle: X\nafter: [P7]\n---\n", "P4-x.md: after names P7, which is not a proposal of this spike"},
		{"cycle", "P1-loop.md", "---\ntitle: Loop\nafter: [P10]\n---\n", "after has a cycle: P1 → P10 → P1"},
		{"duplicate number", "P2-again.md", "---\ntitle: Again\n---\n", "both are P2"},
		{"bad name", "notes.md", "hi\n", "notes.md: not a proposal file name"},
		{"no frontmatter", "P4-x.md", "# X\n", "P4-x.md: missing frontmatter"},
		{"no title", "P4-x.md", "---\nkind: bug\n---\n", "P4-x.md: no title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := validSet(t)
			if tc.name == "cycle" {
				_ = os.Remove(filepath.Join(dir, "P1-parser.md"))
			}
			writeFile(t, dir, tc.file, tc.content)
			err := proposal.Check(dir, []string{"api", "web"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestParseID(t *testing.T) {
	id, err := proposal.ParseID("00087/P3")
	if err != nil || id != (proposal.ID{Spike: 87, N: 3}) || id.String() != "00087/P3" {
		t.Errorf("ParseID = %+v, %v", id, err)
	}
	for _, bad := range []string{"00087/03", "00087", "P3", "00087/P0", "x/P1"} {
		if _, err := proposal.ParseID(bad); err == nil {
			t.Errorf("ParseID(%q) accepted", bad)
		}
	}
}

func TestCloseReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "jobs", "spike-00087", "proposals")
	orig := "---\nkind: feature\ntitle: Split the parser\nstatus: open\n---\n\nWhy.\n"
	path := writeFile(t, dir, "P1-parser.md", orig)

	if _, err := proposal.Reopen(path); err == nil || !strings.Contains(err.Error(), "is open, not closed") {
		t.Errorf("reopen open: %v", err)
	}
	p, err := proposal.Close(path, "split into 00091 and 00092", []int{91, 92})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID.String() != "00087/P1" {
		t.Errorf("id = %s", p.ID)
	}
	got, err := proposal.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != proposal.Closed || got.Outcome != "split into 00091 and 00092" || len(got.Jobs) != 2 || got.Jobs[1] != 92 {
		t.Errorf("closed = %+v", got)
	}
	if !strings.Contains(string(got.Body), "## Outcome\n\nsplit into 00091 and 00092\n") {
		t.Errorf("body = %q", got.Body)
	}
	if _, err := proposal.Close(path, "again", nil); err == nil || !strings.Contains(err.Error(), "is closed, not open") {
		t.Errorf("close twice: %v", err)
	}

	if _, err := proposal.Reopen(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != orig {
		t.Errorf("reopened:\n%s\nwant:\n%s", b, orig)
	}
}

func TestCloseNotKept(t *testing.T) {
	path := writeFile(t, t.TempDir(), "P1-x.md", "---\ntitle: X\n---\n")
	if _, err := proposal.Close(path, "won't do: no", nil); err == nil || !strings.Contains(err.Error(), "not kept") {
		t.Errorf("err = %v", err)
	}
}

func TestKeep(t *testing.T) {
	from := validSet(t)
	to := filepath.Join(t.TempDir(), "jobs", "why-00087", "proposals")
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, to, "P9-earlier.md", "---\ntitle: Earlier\nstatus: open\n---\n")
	if err := proposal.Keep(from, to); err != nil {
		t.Fatal(err)
	}
	ps, err := proposal.Load(to)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 3 || proposal.Find(ps, 9) != nil {
		t.Fatalf("kept %d proposals, earlier left: %v", len(ps), proposal.Find(ps, 9) != nil)
	}
	for _, p := range ps {
		if p.Status != proposal.Open || p.ID.Spike != 87 {
			t.Errorf("%s: status %q", p.ID, p.Status)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(to, "P1-parser.md")); !strings.Contains(string(b), "status: open\n---\n\nWhy.\n") {
		t.Errorf("P1 = %q", b)
	}

	// None: no proposals directory.
	if err := proposal.Keep(filepath.Join(t.TempDir(), "none"), to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Errorf("proposals dir left with none: %v", err)
	}
}
