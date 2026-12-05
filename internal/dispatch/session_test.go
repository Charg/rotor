package dispatch_test

import (
	"regexp"
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestExpandSession(t *testing.T) {
	in := []string{"claude", "--session-id", "{session}", "--name=x-{session}"}
	got, id := dispatch.ExpandSession(in)
	if !uuidRe.MatchString(id) {
		t.Fatalf("id = %q, want a v4 UUID", id)
	}
	if want := []string{"claude", "--session-id", id, "--name=x-" + id}; !slices.Equal(got, want) {
		t.Errorf("argv = %q, want %q", got, want)
	}
	if in[2] != "{session}" {
		t.Errorf("input changed: %q", in)
	}
	if _, again := dispatch.ExpandSession(in); again == id {
		t.Errorf("two expansions share id %s", id)
	}

	plain := []string{"codex", "--flag"}
	got, id = dispatch.ExpandSession(plain)
	if id != "" || !slices.Equal(got, plain) {
		t.Errorf("no placeholder: %q, %q", got, id)
	}
}
