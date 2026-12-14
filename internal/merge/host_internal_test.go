package merge

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

// argsGH records each gh call and answers every one with out.
type argsGH struct {
	out   string
	calls []string
}

func (g *argsGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.calls = append(g.calls, strings.Join(args, " "))
	if g.out == "" {
		return nil, errors.New("no reply")
	}
	return []byte(g.out), nil
}

// gh api queries github.com unless told the host, so a GHE PR's reviews must be read from its
// own host.
func TestReadReviewsUsesPRHost(t *testing.T) {
	gh := &argsGH{out: `{"data":{"repository":{"pullRequest":{}}}}`}
	w := &Watcher{GH: gh}
	if _, err := w.readReviews(t.Context(), "https://ghe.example.com/acme/widget/pull/7"); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 1 || !strings.HasPrefix(gh.calls[0], "api graphql --hostname ghe.example.com ") {
		t.Fatalf("gh calls %q, want api graphql --hostname ghe.example.com ...", gh.calls)
	}
	if !strings.Contains(gh.calls[0], "-F owner=acme -F name=widget -F number=7") {
		t.Errorf("gh call %q, want owner acme, name widget, number 7", gh.calls[0])
	}
}

// A reply on a GHE PR's review thread goes to the PR's own host.
func TestPostRepliesUsesPRHost(t *testing.T) {
	root := t.TempDir()
	id := ticket.JobID(1)
	for _, e := range []events.Event{
		{Ticket: id.String(), From: "grading", To: "merging"},
		{Ticket: id.String(), From: "merging", To: "in-progress"},
		{Ticket: id.String(), From: "grading", To: "merging"},
	} {
		if err := events.Append(root, e); err != nil {
			t.Fatal(err)
		}
	}
	rec := MergeRecord{Replies: &ReplyRound{Round: 1, Points: []ReplyPoint{{Key: "T1", Thread: true, Author: "carol"}}}}
	if err := saveRecord(MergeRecordPath(root, id), rec); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFile(t, root, "state/replies/00001.json", `[{"key": "T1", "verdict": "fixed", "reply": "Done."}]`)
	gh := &argsGH{out: "{}"}
	w := &Watcher{Config: config.Config{Root: root, Data: root}, GH: gh}
	if _, err := w.postReplies(t.Context(), subject{ID: id, PR: "https://ghe.example.com/acme/widget/pull/7"}); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 1 || !strings.HasPrefix(gh.calls[0], "api graphql --hostname ghe.example.com ") {
		t.Fatalf("gh calls %q, want api graphql --hostname ghe.example.com ...", gh.calls)
	}
}
