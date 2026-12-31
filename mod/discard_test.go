package mod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
)

// A file that came after the folder was listed is kept, and the error says where.
func TestDiscardKeepsUnlisted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "at", Name)
	testutil.WriteFile(t, dir, "main.js", "rotor's")
	testutil.WriteFile(t, dir, "notes.md", "mine")
	if err := discard(dir, []string{"main.js"}); err == nil || !strings.Contains(err.Error(), "the rest of its folder is in "+dir) {
		t.Errorf("discard = %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "notes.md")); err != nil || string(b) != "mine" {
		t.Errorf("notes.md = %q, %v", b, err)
	}
}
