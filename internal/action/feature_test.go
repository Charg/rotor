package action

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// featureProject writes feature 00004 with spec (whose frontmatter, if any, is fm) and a draft, a
// ready and a done ticket.
func featureProject(t *testing.T, fm string) string {
	t.Helper()
	root := t.TempDir()
	spec := "# Feature four\n\nBody.\n"
	if fm != "" {
		spec = "---\n" + fm + "---\n" + spec
	}
	testutil.WriteFile(t, root, ".scratch/four-00004/spec.md", spec)
	testutil.WriteFile(t, root, ".scratch/four-00004/issues/01-draft.md", "---\ntitle: Draft\nstatus: draft\n---\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/four-00004/issues/02-ready.md", "---\ntitle: Ready\nstatus: ready\n---\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/four-00004/issues/03-done.md", "---\ntitle: Done\nstatus: done\n---\n\nBody.\n")
	testutil.WriteFile(t, root, ".scratch/four-00004/issues/04-draft.md", "---\ntitle: Draft too\nstatus: draft\n---\n\nBody.\n")
	return root
}

func TestReadyFeature(t *testing.T) {
	for _, tt := range []struct{ name, fm string }{
		{"derived draft", ""},
		{"draft", "status: draft\n"},
		{"failed", "status: failed\nattempts: 3\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := featureProject(t, tt.fm)
			res, err := ReadyFeature(root, ticket.Human, 4)
			if err != nil {
				t.Fatal(err)
			}
			f, err := feature.Find(root, 4)
			if err != nil {
				t.Fatal(err)
			}
			if f.Status != ticket.Ready || f.Derived || f.Attempts != 0 {
				t.Errorf("feature %s derived=%v attempts=%d, want ready", f.Status, f.Derived, f.Attempts)
			}
			want := map[int]ticket.Status{1: ticket.Ready, 2: ticket.Ready, 3: ticket.Done, 4: ticket.Ready}
			for _, tk := range f.Tickets {
				if tk.Status != want[tk.ID.Number] {
					t.Errorf("ticket %s is %s, want %s", tk.ID, tk.Status, want[tk.ID.Number])
				}
			}
			if got := res.String(); got != "00004: "+res.Event.From+" → ready (2 draft tickets readied)" {
				t.Errorf("result = %q", got)
			}
			if len(res.Tickets) != 2 || res.Tickets[0].Number != 1 || res.Tickets[1].Number != 4 {
				t.Errorf("readied %v", res.Tickets)
			}
			var log []string
			for _, e := range readEvents(t, root) {
				log = append(log, e.Ticket+" "+e.From+"→"+e.To+" "+e.Actor)
			}
			wantLog := []string{"00004/01 draft→ready human", "00004/04 draft→ready human", "00004 " + res.Event.From + "→ready human"}
			if strings.Join(log, "\n") != strings.Join(wantLog, "\n") {
				t.Errorf("events:\n%s\nwant:\n%s", strings.Join(log, "\n"), strings.Join(wantLog, "\n"))
			}
		})
	}
}

func TestReadyFeatureRejects(t *testing.T) {
	tests := []struct {
		name, fm string
		actor    ticket.Actor
		want     string
	}{
		{"inbox", "status: draft\nkind: inbox\n", ticket.Human, "feature 00004 is the concern inbox: it is never readied"},
		{"in progress", "status: in-progress\n", ticket.Human, "feature 00004 is in-progress: only a draft or failed feature can be readied"},
		{"already ready", "status: ready\n", ticket.Human, "feature 00004 is ready: only a draft or failed feature can be readied"},
		{"done", "status: done\n", ticket.Human, "feature 00004 is done: only a draft or failed feature can be readied"},
		{"worker", "status: draft\n", ticket.Worker, "draft → ready is for human, not worker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := featureProject(t, tt.fm)
			_, err := ReadyFeature(root, tt.actor, 4)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			f, err := feature.Find(root, 4)
			if err != nil {
				t.Fatal(err)
			}
			for _, tk := range f.Tickets {
				if tk.ID.Number == 1 && tk.Status != ticket.Draft {
					t.Errorf("ticket %s moved to %s on a rejected ready", tk.ID, tk.Status)
				}
			}
			if evs := readEvents(t, root); len(evs) != 0 {
				t.Errorf("rejected ready logged %v", evs)
			}
		})
	}
	if _, err := ReadyFeature(t.TempDir(), ticket.Human, 9); err == nil || !strings.Contains(err.Error(), "no feature 00009") {
		t.Errorf("missing feature: err = %v", err)
	}
}
