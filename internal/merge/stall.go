package merge

import (
	"fmt"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/escalate"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/ticket"
)

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

// watchStall times how long t's open PR p has kept its head and merge state in this stay in
// merging. Once that reaches
// stall_after it logs a stall (escalate.StallPrefix), which escalate turns into a `rotor: stalled`
// line for mgmt: the catch-all for whatever keeps a PR from landing that the watcher doesn't
// recognise. A stall is logged once per head, ever; the log is what says so, so a restart never logs
// a second one. A job waiting on its merges_after doesn't stall; its clock starts once the wait
// ends.
func (w *Watcher) watchStall(t subject, p pr) error {
	data := w.data()
	path := MergeRecordPath(data, t.ID)
	rec, err := loadRecord[MergeRecord](path)
	if err != nil {
		return err
	}
	round, err := mergingRound(data, t.ID)
	if err != nil {
		return err
	}
	if len(t.waiting) > 0 {
		// No stall while waiting on merges_after: the clock starts when the wait ends.
		if rec.StallSince.IsZero() {
			return nil
		}
		rec.StallSince = time.Time{}
		return saveRecord(path, rec)
	}
	state := p.MergeStateStatus + "/" + p.Mergeable
	now := w.now()
	if rec.StallHead != p.HeadRefOid || rec.StallState != state || rec.StallRound != round || rec.StallSince.IsZero() {
		rec.StallHead, rec.StallState, rec.StallRound, rec.StallSince = p.HeadRefOid, state, round, now
		return saveRecord(path, rec)
	}
	after := w.Config.StallAfter
	if now.Sub(rec.StallSince) < after {
		return nil
	}
	marker := escalate.StallPrefix + "PR " + t.PR + " at " + p.HeadRefOid + " "
	logged, err := stallLogged(data, t.ID, marker)
	if err != nil || logged {
		return err
	}
	detail := fmt.Sprintf("%sunchanged for %s since %s (merge state %s, mergeable %s, review decision %s)",
		marker, after, rec.StallSince.Format(time.RFC3339), or(p.MergeStateStatus, "none"), or(p.Mergeable, "none"),
		or(p.ReviewDecision, "none"))
	_, err = t.move(data, ticket.Merging, detail, change{})
	return err
}

// stallLogged reports whether id's event log has a stall starting with marker.
func stallLogged(data string, id ticket.ID, marker string) (bool, error) {
	evs, err := events.Read(data)
	if err != nil {
		return false, err
	}
	for _, e := range evs {
		if e.Ticket == id.String() && strings.HasPrefix(e.Detail, marker) {
			return true, nil
		}
	}
	return false, nil
}
