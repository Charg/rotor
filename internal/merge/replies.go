package merge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/grade"
	"github.com/Charg/rotor/internal/home"
	"github.com/Charg/rotor/internal/ticket"
)

// ReplyRound is a review PR round's points and how far rotor got posting the worker's replies to
// them, kept in MergeRecord.Replies.
type ReplyRound struct {
	// Round is the stay in merging (mergingRound) the job bounced from. The replies are posted once
	// the job is back in merging with its PR, a later stay.
	Round int `json:"round"`
	// Points are the review points the worker was sent, each needing a reply.
	Points []ReplyPoint `json:"points"`
	// Rerequest are the logins whose reviews requested changes: asked to review again once the
	// replies are up.
	Rerequest []string `json:"rerequest,omitempty"`
	// Posted are the keys of the replies already posted. Done: rotor is finished with the round
	// (its replies posted, or given up, and review re-requested).
	Posted []string `json:"posted,omitempty"`
	Done   bool     `json:"done,omitempty"`
	// Failures counts the failed attempts to post, failing since FailingSince; the next attempt waits
	// for NextTry (see postGiveUpAfter).
	Failures     int       `json:"failures,omitempty"`
	FailingSince time.Time `json:"failing_since,omitzero"`
	NextTry      time.Time `json:"next_try,omitzero"`
	// Message is the review message the round's worker was sent: a worker that never got it (one
	// dispatched later) reads it in submit's refusal.
	Message string `json:"message,omitempty"`
}

// ReplyPoint is one review point: an unresolved inline thread (Thread) or a review's body, keyed
// by the thread's or the review's GitHub node ID.
type ReplyPoint struct {
	Key    string `json:"key"`
	Thread bool   `json:"thread,omitempty"`
	Author string `json:"author"`
}

// Keys are the round's point keys, in order.
func (r ReplyRound) Keys() []string {
	keys := make([]string, len(r.Points))
	for i, p := range r.Points {
		keys[i] = p.Key
	}
	return keys
}

// Reply is the worker's answer to one review point, an entry of the replies file.
type Reply struct {
	Key string `json:"key"`
	// Verdict is grade.VerdictFixed, VerdictDeclined or VerdictAsked.
	Verdict string `json:"verdict"`
	// Reply is the text rotor posts for the reviewer.
	Reply string `json:"reply"`
}

// RepliesPath is <data>/state/replies/<NNNNN>.json, where job serial's worker writes its replies
// to a review PR round's points.
func RepliesPath(data string, serial int) string {
	return filepath.Join(data, home.State, "replies", fmt.Sprintf("%05d.json", serial))
}

// ParseReplies parses a replies file: a JSON list of replies, each with a known verdict, a reply
// and a key that is one of points and no other entry's.
func ParseReplies(b []byte, points []string) ([]Reply, error) {
	var replies []Reply
	if err := json.Unmarshal(b, &replies); err != nil {
		return nil, fmt.Errorf("not a JSON list of replies: %w", err)
	}
	seen := map[string]bool{}
	for i, r := range replies {
		switch {
		case !slices.Contains(points, r.Key):
			return nil, fmt.Errorf("entry %d: key %q is not one of this round's review points (%s)", i+1, r.Key, strings.Join(points, ", "))
		case seen[r.Key]:
			return nil, fmt.Errorf("entry %d: a second reply to %s", i+1, r.Key)
		case r.Verdict != grade.VerdictFixed && r.Verdict != grade.VerdictDeclined && r.Verdict != grade.VerdictAsked:
			return nil, fmt.Errorf("entry %d (%s): verdict %q is not %s, %s or %s", i+1, r.Key, r.Verdict,
				grade.VerdictFixed, grade.VerdictDeclined, grade.VerdictAsked)
		case strings.TrimSpace(r.Reply) == "":
			return nil, fmt.Errorf("entry %d (%s): empty reply", i+1, r.Key)
		}
		seen[r.Key] = true
	}
	return replies, nil
}

// pendingReplies is job serial's review PR round whose replies aren't posted yet, if any, and its
// record.
func pendingReplies(data string, id ticket.ID) (MergeRecord, bool, error) {
	rec, err := loadRecord[MergeRecord](MergeRecordPath(data, id))
	if err != nil {
		return rec, false, err
	}
	return rec, rec.Replies != nil && !rec.Replies.Done && len(rec.Replies.Points) > 0, nil
}

// loadReplies reads and parses job serial's replies file for round, and checks it answers every
// point.
func loadReplies(data string, serial int, round ReplyRound) ([]Reply, error) {
	path := RepliesPath(data, serial)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("write a reply to each review point to %s (see rotor's review message)", path)
	}
	if err != nil {
		return nil, err
	}
	replies, err := ParseReplies(b, round.Keys())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var missing []string
	for _, k := range round.Keys() {
		if !slices.ContainsFunc(replies, func(r Reply) bool { return r.Key == k }) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s has no reply to review point%s %s", path, plural(len(missing)), strings.Join(missing, ", "))
	}
	return replies, nil
}

// CheckReplies refuses job serial's submit while its last move out of merging was a review PR
// round and its replies file is missing, unparseable or misses one of the round's points. It reads
// only what rotor recorded at the bounce (MergeRecord.Replies), so it needs no network.
func CheckReplies(data string, serial int) error {
	id := ticket.JobID(serial)
	rec, pending, err := pendingReplies(data, id)
	if err != nil || !pending {
		return err
	}
	round, err := mergingRound(data, id)
	if err != nil {
		return err
	}
	if rec.Replies.Round != round {
		// Back in merging since: the round is over.
		return nil
	}
	if _, err := loadReplies(data, serial, *rec.Replies); err != nil {
		msg := ""
		if m := strings.TrimSpace(rec.Replies.Message); m != "" {
			// A worker dispatched after the bounce never got the message: this is where it reads it.
			msg = "\n\nThe review round's message follows.\n\n" + m
		}
		return fmt.Errorf("can't submit after a PR review round: %w%s", err, msg)
	}
	return nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
