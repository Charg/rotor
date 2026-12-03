package ticket_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const sample = `---
title: Dispatch and reap
status: ready          # see state machine
blocked_by: ["02", "00003/01"]
touches: ["internal/dispatch/**"]
attempts: 0
worker: ""
branch: ""
---

# 04 - Dispatch and reap

**What to build:** things.
---
Not frontmatter.
`

var id04 = ticket.ID{Feature: 1, Number: 4}

func parse(t *testing.T, data string) *ticket.Ticket {
	t.Helper()
	tk, err := ticket.Parse(id04, "rotor", "dispatch-reap", "/x/04-dispatch-reap.md", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestParse(t *testing.T) {
	tk := parse(t, sample)
	if tk.Title != "Dispatch and reap" || tk.Status != ticket.Ready {
		t.Fatalf("unexpected fields: %+v", tk)
	}
	want := []ticket.ID{{Feature: 1, Number: 2}, {Feature: 3, Number: 1}}
	if len(tk.BlockedBy) != 2 || tk.BlockedBy[0] != want[0] || tk.BlockedBy[1] != want[1] {
		t.Fatalf("BlockedBy = %v, want %v", tk.BlockedBy, want)
	}
	if !strings.HasPrefix(string(tk.Body), "\n# 04 - Dispatch and reap") || !strings.Contains(string(tk.Body), "---\nNot frontmatter.") {
		t.Fatalf("Body = %q", tk.Body)
	}
}

func TestRoundTripUnchangedIsByteIdentical(t *testing.T) {
	out, err := parse(t, sample).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != sample {
		t.Fatalf("round trip changed the file:\n%s", out)
	}
}

func TestRoundTripRealTickets(t *testing.T) {
	// Every ticket in this repo's own .scratch, when present, must round-trip unchanged.
	store, err := ticket.Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range store.Tickets {
		orig, err := os.ReadFile(tk.Path)
		if err != nil {
			t.Fatal(err)
		}
		out, err := tk.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != string(orig) {
			t.Errorf("%s: round trip changed the file", tk.Path)
		}
	}
}

func TestSettersKeepCommentsStyleAndBody(t *testing.T) {
	tk := parse(t, sample)
	tk.SetStatus(ticket.Done)
	out, err := tk.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{
		"status: done # see state machine\n",
		`blocked_by: ["02", "00003/01"]` + "\n",
		"---\n\n# 04 - Dispatch and reap",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, string(tk.Body)) {
		t.Errorf("body changed:\n%s", got)
	}
	again, err := ticket.Parse(id04, "rotor", "dispatch-reap", tk.Path, out)
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != ticket.Done {
		t.Fatalf("re-parse lost edits: %+v", again)
	}
}

func TestLegacyFieldsDroppedOnSave(t *testing.T) {
	data := strings.Replace(sample, "branch: \"\"\n", "branch: \"rotor/x\"\nworktree: /w\npr: \"https://example.invalid/pr/1\"\n", 1)
	tk := parse(t, data)
	tk.SetStatus(ticket.Done)
	out, err := tk.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"attempts:", "worker:", "branch:", "worktree:", "pr:"} {
		if strings.Contains(string(out), "\n"+key) {
			t.Errorf("saved ticket still has %s:\n%s", key, out)
		}
	}
	if !strings.Contains(string(out), "touches:") {
		t.Errorf("saved ticket lost touches:\n%s", out)
	}
}

func TestLegacyStatuses(t *testing.T) {
	tk := parse(t, strings.Replace(sample, "status: ready ", "status: failed ", 1))
	if tk.Status != ticket.Ready || tk.Legacy() {
		t.Fatalf("failed ticket loaded as %s (legacy %v), want ready", tk.Status, tk.Legacy())
	}
	out, _ := tk.Marshal()
	if !strings.Contains(string(out), "status: ready") {
		t.Fatalf("failed ticket not saved as ready:\n%s", out)
	}
	for _, st := range ticket.LegacyStatuses {
		tk := parse(t, strings.Replace(sample, "status: ready ", "status: "+string(st)+" ", 1))
		if tk.Status != st || !tk.Legacy() {
			t.Errorf("%s ticket loaded as %s (legacy %v)", st, tk.Status, tk.Legacy())
		}
	}
	if parse(t, sample).Legacy() {
		t.Error("ready ticket reported legacy")
	}
}

func TestCheckLegacy(t *testing.T) {
	root := t.TempDir()
	tkt := func(status string) string { return "---\ntitle: T\nstatus: " + status + "\n---\n" }
	testutil.WriteFile(t, root, ".scratch/a-00001/issues/01-x.md", tkt("done"))
	testutil.WriteFile(t, root, ".scratch/a-00001/issues/02-y.md", tkt("ready"))
	testutil.WriteFile(t, root, ".scratch/a-00001/issues/03-z.md", tkt("failed"))
	if err := ticket.CheckLegacyAt(root); err != nil {
		t.Fatalf("CheckLegacyAt = %v, want nil", err)
	}
	testutil.WriteFile(t, root, ".scratch/a-00001/issues/04-w.md", tkt("in-progress"))
	testutil.WriteFile(t, root, ".scratch/b-00002/issues/01-v.md", tkt("review"))
	err := ticket.CheckLegacyAt(root)
	var le *ticket.LegacyError
	if !errors.As(err, &le) || len(le.Tickets) != 2 {
		t.Fatalf("CheckLegacyAt = %v, want a LegacyError naming two tickets", err)
	}
	for _, want := range []string{"00001/04 (in-progress)", "00002/01 (review)", "no longer runs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for name, tc := range map[string]struct{ data, want string }{
		"no frontmatter":   {"# just markdown\n", "missing frontmatter"},
		"unterminated":     {"---\ntitle: x\n", "unterminated"},
		"not a mapping":    {"---\n- a\n---\n", "mapping"},
		"bad status":       {"---\nstatus: doing\n---\n", `status "doing"`},
		"bad blocker":      {"---\nstatus: ready\nblocked_by: [\"x1\"]\n---\n", "blocked_by"},
		"invalid yaml":     {"---\nstatus: [\n---\n", "frontmatter"},
		"missing status":   {"---\ntitle: x\n---\n", `status ""`},
		"wrong field type": {"---\nstatus: ready\ntouches: lots\n---\n", "frontmatter"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ticket.Parse(id04, "rotor", "s", "p", []byte(tc.data))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{"00001/04": "00001/04", "1/4": "00001/04", "12/10": "00012/10"} {
		id, err := ticket.ParseID(in)
		if err != nil || id.String() != want {
			t.Errorf("ParseID(%q) = %v, %v; want %s", in, id, err, want)
		}
	}
	for _, in := range []string{"", "4", "00001-04", "123456/1", "1/123"} {
		if _, err := ticket.ParseID(in); err == nil {
			t.Errorf("ParseID(%q) succeeded, want error", in)
		}
	}
}

func TestLoadStore(t *testing.T) {
	root := t.TempDir()
	tkt := func(status string) string { return "---\ntitle: T\nstatus: " + status + "\n---\nbody\n" }
	testutil.WriteFile(t, root, ".scratch/beta-00002/issues/01-first.md", tkt("ready"))
	testutil.WriteFile(t, root, ".scratch/alpha-00001/issues/02-second.md", tkt("draft"))
	testutil.WriteFile(t, root, ".scratch/alpha-00001/issues/01-first.md", tkt("done"))
	testutil.WriteFile(t, root, ".scratch/alpha-00001/issues/03-broken.md", "no frontmatter\n")
	testutil.WriteFile(t, root, ".scratch/alpha-00001/spec.md", "spec\n")
	testutil.WriteFile(t, root, ".scratch/alpha-00001/issues/notes.txt", "ignored\n")
	testutil.WriteFile(t, root, ".scratch/legacy/issues/01-x.md", tkt("ready")) // no serial: ignored

	s, err := ticket.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tk := range s.Tickets {
		ids = append(ids, tk.ID.String()+":"+tk.FeatureSlug+":"+tk.Slug)
	}
	if got := strings.Join(ids, " "); got != "00001/01:alpha:first 00001/02:alpha:second 00002/01:beta:first" {
		t.Fatalf("tickets = %s", got)
	}
	if len(s.Problems) != 1 || !strings.Contains(s.Problems[0].Error(), "03-broken.md") {
		t.Fatalf("problems = %v", s.Problems)
	}
	if s.Get(ticket.ID{Feature: 2, Number: 1}) == nil || s.Get(ticket.ID{Feature: 9, Number: 9}) != nil {
		t.Fatal("Get returned the wrong ticket")
	}
}

func TestLoadNoScratch(t *testing.T) {
	s, err := ticket.Load(t.TempDir())
	if err != nil || len(s.Tickets) != 0 {
		t.Fatalf("Load = %v, %v", s, err)
	}
}

func TestWriteFile(t *testing.T) {
	root := t.TempDir()
	path := testutil.WriteFile(t, root, ".scratch/a-00001/issues/04-dispatch-reap.md", sample)
	s, err := ticket.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	tk := s.Tickets[0]
	tk.SetStatus(ticket.Done)
	if err := ticket.WriteFile(tk); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "status: done") {
		t.Fatalf("file not updated:\n%s", data)
	}
	out, _ := tk.Marshal()
	if string(out) != string(data) {
		t.Fatal("ticket raw bytes out of sync with file after write")
	}
}
