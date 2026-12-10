package merge_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/merge"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

const (
	mutationCmd  = "api graphql --hostname github.com -f query=mutation"
	commentCmd   = "pr comment " + prURL
	addReviewCmd = "pr edit " + prURL + " --add-reviewer"
)

// replyRound is job 00001 back in merging after a review PR round (its first stay in merging) with
// the given record, whose points are threads T1 and T2 by carol and the bodies of reviews R1 by
// carol and R2 by dave, and the worker's replies to all four. extra goes in the spec's frontmatter.
func replyRound(t *testing.T, posted string, extra ...string) (config.Config, *fakeGH) {
	t.Helper()
	cfg := project(t, config.MergePR, ticket.Merging, extra...)
	withRemote(t, cfg.Root)
	for _, e := range []events.Event{
		{Ticket: "00001", From: "grading", To: "merging", Actor: "rotor"},
		{Ticket: "00001", From: "merging", To: "in-progress", Actor: "rotor", Detail: "PR round 1/3: PR " + prURL + " has changes requested"},
		{Ticket: "00001", From: "in-progress", To: "grading", Actor: "worker"},
		{Ticket: "00001", From: "grading", To: "merging", Actor: "rotor"},
	} {
		if err := events.Append(cfg.Root, e); err != nil {
			t.Fatal(err)
		}
	}
	writeRecord(t, cfg.Root, `{"round": 1, "reason": "review", "sent": true, "reviews": ["R1", "R2"], "replies": {"round": 1,
		"points": [{"key": "R1", "author": "carol"}, {"key": "R2", "author": "dave"},
			{"key": "T1", "thread": true, "author": "carol"}, {"key": "T2", "thread": true, "author": "carol"}],
		"rerequest": ["carol"], "posted": [`+posted+`]}}`)
	testutil.WriteFile(t, cfg.Root, ".rotor/replies/00001.json", `[
		{"key": "T1", "verdict": "fixed", "reply": "Renamed it in abc1234."},
		{"key": "T2", "verdict": "declined", "reply": "The other callers use this name too."},
		{"key": "R1", "verdict": "declined", "reply": "Out of scope here."},
		{"key": "R2", "verdict": "fixed", "reply": "Added the test in abc1234."}]`)
	gh := &fakeGH{replies: map[string]ghReply{
		listCmd:      {out: `[{"url": "` + prURL + `", "state": "OPEN", "headRefOid": "y"}]`},
		mutationCmd:  {out: "{}"},
		commentCmd:   {},
		addReviewCmd: {},
		// Once posted, a later pass finds the PR merged.
		"pr view " + prURL: {out: `{"state": "MERGED"}`},
	}}
	return cfg, gh
}

// count is the number of gh calls starting with prefix.
func (g *fakeGH) count(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			n++
		}
	}
	return n
}

// threadCalls are the thread IDs of the replies gh posted on threads.
func threadCalls(gh *fakeGH) []string {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	var ids []string
	for _, c := range gh.calls {
		if strings.HasPrefix(strings.Join(c, " "), mutationCmd) {
			for _, a := range c {
				if id, ok := strings.CutPrefix(a, "thread="); ok {
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

func TestRepliesPostedOnReadopt(t *testing.T) {
	cfg, gh := replyRound(t, "")
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(threadCalls(gh), " "); got != "T1 T2" {
		t.Errorf("thread replies on %q, want T1 T2", got)
	}
	comment := gh.called(commentCmd)
	if p := gh.count(commentCmd); p != 1 || comment[len(comment)-2] != "--body" {
		t.Fatalf("PR comments %d: %q", p, comment)
	}
	if body := comment[len(comment)-1]; body != "@carol Out of scope here.\n\n@dave Added the test in abc1234." {
		t.Errorf("PR comment %q", body)
	}
	if got := gh.called(addReviewCmd); strings.Join(got, " ") != addReviewCmd+" carol" || gh.count(addReviewCmd) != 1 {
		t.Errorf("re-requested %q", got)
	}
	want := "posted 4 replies to the review of PR " + prURL + " (2 fixed, 2 declined); asked @carol to review again"
	if detail != want {
		t.Errorf("detail %q, want %q", detail, want)
	}
	rec := readRecord(t, cfg.Root)
	if !rec.Replies.Done || len(rec.Replies.Posted) != 4 {
		t.Errorf("replies round %+v", rec.Replies)
	}
	if _, err := os.Stat(merge.RepliesPath(cfg.Root, 1)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("replies file left: %v", err)
	}
	if f := status(t, cfg.Root); f.Status != ticket.Merging || f.PR != prURL {
		t.Fatalf("status %s pr %q", f.Status, f.PR)
	}

	// The next pass posts nothing again.
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if n, c, e := len(threadCalls(gh)), gh.count(commentCmd), gh.count(addReviewCmd); n != 2 || c != 1 || e != 1 {
		t.Errorf("second pass posted again: %d thread replies, %d comments, %d re-requests", n, c, e)
	}
}

// A restart after posting some of the replies posts only the rest.
func TestRepliesPostedOnceAcrossRestart(t *testing.T) {
	cfg, gh := replyRound(t, `"T1"`, `pr: "`+prURL+`"`)
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(threadCalls(gh), " "); got != "T2" {
		t.Errorf("thread replies on %q, want T2 only", got)
	}
	if gh.count(commentCmd) != 1 {
		t.Errorf("PR comments %d", gh.count(commentCmd))
	}

	cfg2, gh2 := replyRound(t, `"T1", "T2", "R1", "R2"`, `pr: "`+prURL+`"`)
	if _, err := watcher(cfg2, gh2).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if len(threadCalls(gh2)) != 0 || gh2.count(commentCmd) != 0 || gh2.count(addReviewCmd) != 1 {
		t.Errorf("posted again: %q", gh2.calls)
	}
}

// A reviewer that can't be asked again (a bot) is a note, not an error.
func TestRepliesRerequestFails(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	openUnknown(gh)
	gh.replies[addReviewCmd] = ghReply{err: errors.New("could not request reviewer: 'carol' not found\nmore")}
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "posted 4 replies") || !strings.Contains(detail, "couldn't ask @carol to review again: could not request reviewer: 'carol' not found") {
		t.Errorf("detail %q", detail)
	}
	if s := status(t, cfg.Root).Status; s != ticket.Merging {
		t.Fatalf("status %s", s)
	}
	if !readRecord(t, cfg.Root).Replies.Done {
		t.Error("round not done")
	}
}

// openUnknown makes the next pass find the PR open, its mergeability still unknown, so watching it
// does nothing more.
func openUnknown(gh *fakeGH) {
	gh.replies["pr view "+prURL] = ghReply{out: `{"state": "OPEN", "headRefOid": "y", "mergeable": "UNKNOWN"}`}
}

// watcherAt is a Watcher whose clock reads *now.
func watcherAt(cfg config.Config, gh *fakeGH, now *time.Time) *merge.Watcher {
	w := watcher(cfg, gh)
	w.Now = func() time.Time { return *now }
	return w
}

// A failure to post leaves the job merging, the PR still watched, and the rest of the replies for
// a later try.
func TestRepliesPostFailureRetried(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	gh.replies[commentCmd] = ghReply{err: errors.New("network down")}
	gh.replies["pr view "+prURL] = ghReply{out: `{"state": "MERGED"}`}
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "PR review replies not posted yet: ") || !strings.Contains(detail, "network down") {
		t.Fatalf("detail %q", detail)
	}
	// The PR was still watched: its merge was noticed.
	if s := status(t, cfg.Root).Status; s != ticket.Done {
		t.Fatalf("status %s, want done", s)
	}
	rec := readRecord(t, cfg.Root)
	if rec.Replies.Done || strings.Join(rec.Replies.Posted, " ") != "T1 T2" || rec.Replies.Failures != 1 || rec.Replies.NextTry.IsZero() {
		t.Fatalf("replies round %+v", rec.Replies)
	}
}

// A failure's own writes wake the next pass at once: it waits for the retry, quietly, and the
// retry once due posts the rest.
func TestRepliesPostRetryThenSucceed(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	openUnknown(gh)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	gh.replies[commentCmd] = ghReply{err: errors.New("HTTP 502")}
	if _, err := watcherAt(cfg, gh, &now).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if d, err := watcherAt(cfg, gh, &now).WatchMerge(t.Context(), id1); err != nil || d != "" || gh.count(commentCmd) != 1 {
		t.Fatalf("retried before due: %q, %v, %d comments", d, err, gh.count(commentCmd))
	}
	gh.replies[commentCmd] = ghReply{}
	now = now.Add(time.Minute)
	detail, err := watcherAt(cfg, gh, &now).WatchMerge(t.Context(), id1)
	if err != nil || !strings.HasPrefix(detail, "posted 4 replies") || !strings.Contains(detail, "asked @carol") {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if len(threadCalls(gh)) != 2 || !readRecord(t, cfg.Root).Replies.Done {
		t.Fatalf("retry: %d thread replies, record %+v", len(threadCalls(gh)), readRecord(t, cfg.Root).Replies)
	}
}

// A reply that can never be posted (a deleted thread, a locked conversation) is given up once
// posting has failed for an hour; review is still re-requested.
func TestRepliesPostGivesUp(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	openUnknown(gh)
	gh.replies[commentCmd] = ghReply{err: errors.New("conversation is locked")}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var detail string
	for range 20 {
		var err error
		if detail, err = watcherAt(cfg, gh, &now).WatchMerge(t.Context(), id1); err != nil {
			t.Fatal(err)
		}
		if readRecord(t, cfg.Root).Replies.Done {
			break
		}
		now = now.Add(15 * time.Minute)
	}
	if !strings.Contains(detail, "gave up posting the rest after 5 failures over 1h0m0s (2 of 4 posted): ") ||
		!strings.HasPrefix(detail, "posted 2 replies to the review of PR "+prURL+" (1 fixed, 1 declined); asked @carol to review again") {
		t.Fatalf("detail %q", detail)
	}
	if !readRecord(t, cfg.Root).Replies.Done || gh.count(addReviewCmd) != 1 {
		t.Fatal("round not done, or review not re-requested")
	}
	now = now.Add(time.Hour)
	if d, err := watcherAt(cfg, gh, &now).WatchMerge(t.Context(), id1); err != nil || d != "" || gh.count(commentCmd) != 5 {
		t.Fatalf("after giving up: %q, %v, %d comments", d, err, gh.count(commentCmd))
	}
}

// No replies file to post from: the round is closed with a note, nothing is posted, and the PR is
// watched on.
func TestRepliesMissingGivesUp(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	openUnknown(gh)
	if err := os.Remove(merge.RepliesPath(cfg.Root, 1)); err != nil {
		t.Fatal(err)
	}
	detail, err := watcher(cfg, gh).WatchMerge(t.Context(), id1)
	if err != nil || !strings.HasPrefix(detail, "PR review replies not posted: ") {
		t.Fatalf("WatchMerge = %q, %v", detail, err)
	}
	if !readRecord(t, cfg.Root).Replies.Done || len(threadCalls(gh)) != 0 || gh.count(commentCmd) != 0 || gh.count(addReviewCmd) != 0 {
		t.Fatalf("posted %q, record %+v", gh.calls, readRecord(t, cfg.Root).Replies)
	}
	if gh.count("pr view "+prURL) != 1 {
		t.Error("PR not watched")
	}
	if d, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil || d != "" {
		t.Fatalf("next pass: %q, %v", d, err)
	}
}

// Still in the stay the round bounced from (no new push yet): nothing is posted and the round stays
// open.
func TestRepliesWaitForReadopt(t *testing.T) {
	cfg, gh := replyRound(t, "", `pr: "`+prURL+`"`)
	writeRecord(t, cfg.Root, `{"replies": {"round": 2, "points": [{"key": "R1", "author": "carol"}, {"key": "R2", "author": "dave"},
		{"key": "T1", "thread": true, "author": "carol"}, {"key": "T2", "thread": true, "author": "carol"}], "rerequest": ["carol"]}}`)
	if _, err := watcher(cfg, gh).WatchMerge(t.Context(), id1); err != nil {
		t.Fatal(err)
	}
	if len(threadCalls(gh)) != 0 || gh.count(commentCmd) != 0 || gh.count(addReviewCmd) != 0 {
		t.Fatalf("posted: %q", gh.calls)
	}
	if rr := readRecord(t, cfg.Root).Replies; rr.Done || len(rr.Posted) != 0 {
		t.Fatalf("replies round %+v", rr)
	}
}
