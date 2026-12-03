package feature_test

import (
	"os"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAskOnSpec(t *testing.T) {
	root := workRepo(t, ticket.InProgress)
	ev, err := feature.Ask(root, 3, 0, "  Which lock?\n")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Ticket != "00003" || ev.From != "in-progress" || ev.To != "needs-input" || ev.Actor != "worker" || ev.Detail != "Which lock?" {
		t.Errorf("event %+v", ev)
	}
	f, err := feature.Find(root, 3)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.NeedsInput || !strings.HasSuffix(string(f.Body), "# Demo\n\n## Question\n\nWhich lock?\n") {
		t.Errorf("feature %s:\n%s", f.Status, f.Body)
	}
	if q, tk := f.Question(); q != "Which lock?" || tk != nil {
		t.Errorf("question %q on %v", q, tk)
	}
	for _, tk := range f.Tickets {
		if strings.Contains(string(tk.Body), "Question") {
			t.Errorf("ticket %s got the question", tk.ID)
		}
	}
}

func TestAskOnTicket(t *testing.T) {
	root := workRepo(t, ticket.InProgress)
	ev, err := feature.Ask(root, 3, 2, "Which lock?")
	if err != nil {
		t.Fatal(err)
	}
	if ev.To != "needs-input" || ev.Detail != "on ticket 02: Which lock?" {
		t.Errorf("event %+v", ev)
	}
	f, _ := feature.Find(root, 3)
	if f.Status != ticket.NeedsInput || strings.Contains(string(f.Body), "Question") {
		t.Errorf("feature %s:\n%s", f.Status, f.Body)
	}
	tk := f.Ticket(2)
	if tk.Status != ticket.Ready || !strings.HasSuffix(string(tk.Body), "## Question\n\nWhich lock?\n") {
		t.Errorf("ticket %s:\n%s", tk.Status, tk.Body)
	}
	if q, on := f.Question(); q != "Which lock?" || on == nil || on.ID.Number != 2 {
		t.Errorf("question %q on %v", q, on)
	}

	// The answer goes beside the question, and the question is closed.
	got, err := feature.RecordAnswer(f, "flock")
	if err != nil || got == nil || got.ID.Number != 2 {
		t.Fatalf("answer on %v, %v", got, err)
	}
	if body := read(t, tk.Path); !strings.HasSuffix(body, "## Question\n\nWhich lock?\n\n## Answer\n\nflock\n") {
		t.Errorf("ticket file:\n%s", body)
	}
	f, _ = feature.Find(root, 3)
	if q, on := f.Question(); q != "" || on != nil {
		t.Errorf("question still open: %q on %v", q, on)
	}
}

func TestAskRejects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status ticket.Status
		n      int
		q      string
		want   string
	}{
		{"not in progress", ticket.Ready, 0, "q", "feature 00003 is ready, not in-progress"},
		{"no such ticket", ticket.InProgress, 7, "q", "feature 00003: no ticket 07"},
		{"empty", ticket.InProgress, 0, " \n", "empty question"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := workRepo(t, tc.status)
			before := read(t, root+"/.scratch/demo-00003/spec.md")
			if _, err := feature.Ask(root, 3, tc.n, tc.q); err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if read(t, root+"/.scratch/demo-00003/spec.md") != before {
				t.Error("a refused ask changed the spec")
			}
		})
	}
}

func TestQuestionSkipsAnsweredAndFenced(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, root, ".scratch/demo-00003/spec.md",
		"---\nstatus: needs-input\n---\n# Demo\n\n## Question\n\nOld?\n\n## Answer\n\nYes.\n\n## Question\n\nNew?\n\n```md\n## Not a heading\n```\n")
	f, err := feature.Find(root, 3)
	if err != nil {
		t.Fatal(err)
	}
	if q, on := f.Question(); on != nil || !strings.HasPrefix(q, "New?") {
		t.Errorf("question %q on %v", q, on)
	}
}
