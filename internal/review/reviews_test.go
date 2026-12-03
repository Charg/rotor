package review_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/ticket"
)

const graphqlCmd = "api graphql"

type cannedReview struct{ id, author, body, commit string }

type cannedThread struct {
	resolved     bool
	path         string
	line         int
	review, body string
}

// reviews sets what the PR's reviews GraphQL query returns.
func (p *checksProject) reviews(t *testing.T, reviews []cannedReview, threads []cannedThread) {
	t.Helper()
	type obj = map[string]any
	var rs, ths []obj
	for _, r := range reviews {
		rs = append(rs, obj{"id": r.id, "author": obj{"login": r.author}, "body": r.body, "commit": obj{"oid": r.commit}})
	}
	for _, th := range threads {
		ths = append(ths, obj{"isResolved": th.resolved, "path": th.path, "line": th.line, "originalLine": th.line,
			"comments": obj{"nodes": []obj{{"author": obj{"login": "carol"}, "body": th.body, "pullRequestReview": obj{"id": th.review}}}}})
	}
	b, err := json.Marshal(obj{"data": obj{"repository": obj{"pullRequest": obj{
		"reviews": obj{"nodes": rs}, "reviewThreads": obj{"nodes": ths},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	p.gh.mu.Lock()
	defer p.gh.mu.Unlock()
	p.gh.replies[graphqlCmd] = ghReply{out: string(b)}
}

func TestChangesRequestedBounces(t *testing.T) {
	p := newChecksProject(t, 1)
	p.view(head, "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
	p.checks(list(check("test", "pass", firstFail)))
	p.reviews(t, []cannedReview{
		{"R1", "carol", "Please rename the flag.", head},
		{"R0", "dave", "Old review.", "0ld0ld0"},
	}, []cannedThread{
		{false, "cmd/main.go", 42, "R1", "This name is confusing."},
		{true, "cmd/main.go", 7, "R1", "Resolved already."},
		{false, "old.go", 3, "R0", "From the old review."},
	})
	p.watch(t)

	f := status(t, p.cfg.Root)
	if f.Status != ticket.InProgress || f.PR != "" || f.Attempts != 1 {
		t.Fatalf("status %s pr %q attempts %d, want in-progress, PR forgotten, attempts untouched", f.Status, f.PR, f.Attempts)
	}
	sent := p.core.Sent(p.worker)
	if len(sent) != 1 {
		t.Fatalf("worker sent %d messages", len(sent))
	}
	msg := sent[0]
	for _, want := range []string{
		"rotor: PR " + prURL + " has changes requested (PR round 1/3).",
		"## Review by @carol\n\nPlease rename the flag.",
		"### cmd/main.go:42 (@carol)\n\nThis name is confusing.",
		"rotor feature ask", "rotor feature submit", "Rotor-Ticket",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	for _, not := range []string{"Old review.", "Resolved already.", "From the old review."} {
		if strings.Contains(msg, not) {
			t.Errorf("message has %q:\n%s", not, msg)
		}
	}
	if q := p.gh.called(graphqlCmd); !strings.Contains(strings.Join(q, " "), "-F owner=o -F name=r -F number=7") {
		t.Errorf("graphql call %q", q)
	}
	if ev := lastEvent(t, p.cfg.Root); ev.Detail != "PR round 1/3: PR "+prURL+" has changes requested" {
		t.Fatalf("event %+v", ev)
	}
}

// A review already sent stays sent: the worker resubmits at the same head, and the PR waits for
// the reviewer instead of bouncing again.
func TestChangesRequestedSentOnce(t *testing.T) {
	p := newChecksProject(t, 0)
	p.view(head, "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
	p.checks(list(check("test", "pass", firstFail)))
	p.reviews(t, []cannedReview{{"R1", "carol", "Fix it.", head}}, nil)
	p.watch(t)
	resubmit(t, p.cfg.Root)
	if d := p.watch(t); d != "" {
		t.Fatalf("detail %q", d)
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.Review {
		t.Fatalf("status %s, want review", s)
	}
	if got := p.core.Sent(p.worker); len(got) != 1 {
		t.Fatalf("worker sent %d messages, want 1", len(got))
	}
}

// The reviewer's request stays on the PR after the worker pushes its fixes: a review on an older
// head isn't sent.
func TestChangesRequestedOlderHead(t *testing.T) {
	p := newChecksProject(t, 0)
	p.view("fff9999", "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
	p.checks(list(check("test", "pass", firstFail)))
	p.reviews(t, []cannedReview{{"R1", "carol", "Fix it.", head}}, nil)
	p.watch(t)
	if s := status(t, p.cfg.Root).Status; s != ticket.Review {
		t.Fatalf("status %s, want review", s)
	}
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("worker sent %q", got)
	}
}

// The board stops after the review is sent, before the feature moves: the restart moves it without
// sending the review again.
func TestChangesRequestedRestartAfterSend(t *testing.T) {
	p := newChecksProject(t, 0)
	p.view(head, "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
	p.reviews(t, []cannedReview{{"R1", "carol", "Fix it.", head}}, nil)
	writeRecord(t, p.cfg.Root, `{"round": 0, "reason": "review", "sent": true, "reviews": ["R1"]}`)
	p.watch(t)
	if got := p.core.Sent(p.worker); len(got) != 0 {
		t.Fatalf("sent again: %q", got)
	}
	if s := status(t, p.cfg.Root).Status; s != ticket.InProgress {
		t.Fatalf("status %s", s)
	}
}

func TestReviewDecisionOtherwiseIgnored(t *testing.T) {
	for _, decision := range []string{"APPROVED", "REVIEW_REQUIRED", ""} {
		p := newChecksProject(t, 0)
		p.view(head, "MERGEABLE", "CLEAN", decision)
		p.checks(list(check("test", "pass", firstFail)))
		if d := p.watch(t); d != "" {
			t.Fatalf("%q: detail %q", decision, d)
		}
		if p.count(graphqlCmd) != 0 {
			t.Fatalf("%q: read reviews", decision)
		}
		if s := status(t, p.cfg.Root).Status; s != ticket.Review {
			t.Fatalf("%q: status %s", decision, s)
		}
	}
}

// A review on the head rotor's gh pr update-branch replaced is still current.
func TestChangesRequestedAcrossUpdateBranch(t *testing.T) {
	p := newChecksProject(t, 0)
	writeRecord(t, p.cfg.Root, `{"updated": "`+head+`"}`)
	p.view("fff9999", "MERGEABLE", "BLOCKED", "CHANGES_REQUESTED")
	p.reviews(t, []cannedReview{{"R1", "carol", "Fix it.", head}}, nil)
	p.watch(t)
	if got := p.core.Sent(p.worker); len(got) != 1 || !strings.Contains(got[0], "Fix it.") {
		t.Fatalf("worker sent %q", got)
	}
}
