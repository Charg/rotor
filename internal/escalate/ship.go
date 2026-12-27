package escalate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Charg/rotor/internal/ship"
)

// Ship escalations (DetectShips). Their Subject is "<repo> <short sha>", Repo and Head the repo and
// the full sha, and their delivery is logged on the repo's ship key (ship.EventKey).
const (
	// ShipFailed: a repo's build of its default branch failed (once per sha). mgmt tells the
	// human with the output's tail and, with their agreement, raises a concern for a fix job; it
	// never retries the build or changes ship state itself (rotor ship is a person's).
	ShipFailed Event = "ship-failed"
	// DeliverFailed: a kept build's delivery has kept failing for DeliverFailedAfter (once per
	// pending delivery). rotor keeps retrying; mgmt tells the human what stops it (a phone
	// offline, a store's credentials).
	DeliverFailed Event = "deliver-failed"
)

// DeliverFailedAfter is how long a delivery fails before mgmt hears of it.
const DeliverFailedAfter = time.Hour

// tailMax is how many characters of a failed build's tail its line carries.
const tailMax = 300

// isShip reports whether ev is a ship escalation, whose Repo is set.
func isShip(ev Event) bool { return ev == ShipFailed || ev == DeliverFailed }

// DetectShips returns the ship escalations the repos' ship records (by repo) call for at now:
//
//   - ship-failed, for a repo whose latest build attempt failed, keyed by its sha alone, so a
//     requested rebuild of the same commit that fails again isn't told twice;
//   - deliver-failed, for a pending delivery whose tries have failed since at least
//     DeliverFailedAfter before now, keyed by its sha and first failure.
//
// A newer attempt, or a delivery that succeeds or is replaced, drops a pending one (Relay.Run).
// It is pure.
func DetectShips(recs map[string]ship.Record, now time.Time) []Escalation {
	repos := make([]string, 0, len(recs))
	for repo := range recs {
		repos = append(repos, repo)
	}
	slices.Sort(repos)
	var out []Escalation
	for _, repo := range repos {
		r := recs[repo]
		if a := r.Attempt; a != nil && a.Outcome == ship.Failed {
			out = append(out, Escalation{Key: key(ShipFailed, repo+" "+a.SHA, time.Time{}), Event: ShipFailed,
				Subject: repo + " " + ship.Short(a.SHA), Repo: repo, Head: a.SHA, Reason: oneLine(a.Tail, tailMax)})
		}
		if d := r.Delivery; d != nil && d.Attempts > 0 && !d.FirstFailure.IsZero() && now.Sub(d.FirstFailure) >= DeliverFailedAfter {
			out = append(out, Escalation{Key: key(DeliverFailed, repo+" "+d.SHA, d.FirstFailure), Event: DeliverFailed,
				Subject: repo + " " + ship.Short(d.SHA), Repo: repo, Head: d.SHA, Since: d.FirstFailure, Tries: d.Attempts,
				Reason: oneLine(d.Error, tailMax)})
		}
	}
	return out
}

// shipLine is a ship escalation's line.
func (e Escalation) shipLine() string {
	see := "see rotor ship status --repo " + e.Repo
	if e.Event == DeliverFailed {
		return fmt.Sprintf("rotor: %s %s - failing since %s (%d tries), rotor keeps retrying: %s - %s", e.Event, e.Subject,
			e.Since.Local().Format("2006-01-02 15:04"), e.Tries, e.Reason, see)
	}
	return fmt.Sprintf("rotor: %s %s - %s - %s", e.Event, e.Subject, e.Reason, see)
}

// shipEscalations is DetectShips over the data directory's ship records. A record that can't be
// read is left out with an error, unread reporting its repo (every repo when the records can't be
// listed).
func shipEscalations(data string, now time.Time) (_ []Escalation, unread func(repo string) bool, errs []error) {
	ents, err := os.ReadDir(ship.Dir(data))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, func(string) bool { return false }, nil
	}
	if err != nil {
		return nil, func(string) bool { return true }, []error{fmt.Errorf("ship escalations: %w", err)}
	}
	recs := map[string]ship.Record{}
	bad := map[string]bool{}
	for _, ent := range ents {
		repo, ok := strings.CutSuffix(ent.Name(), ".json")
		if !ok || ent.IsDir() {
			continue
		}
		r, err := ship.Load(data, repo)
		if err != nil {
			bad[repo] = true
			errs = append(errs, fmt.Errorf("ship %s escalations: %w", repo, err))
			continue
		}
		recs[repo] = r
	}
	return DetectShips(recs, now), func(repo string) bool { return bad[repo] }, errs
}
