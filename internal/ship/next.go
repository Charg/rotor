package ship

import (
	"slices"
	"time"

	"github.com/Charg/rotor/internal/touches"
)

// Step is what a repo's ship needs next.
type Step string

// Steps.
const (
	Nothing Step = ""
	// Build builds Decision.SHA.
	Build Step = "build"
	// Skip records Decision.SHA as shipped without a build: no file changed since the last ship
	// matches when.
	Skip Step = "skip"
)

// Decision is Next's answer.
type Decision struct {
	Step Step
	SHA  string
	// Reason says why, for the log.
	Reason string
}

// Next decides what a repo whose record is rec needs, its default branch at head. changed are
// the files that differ between rec.Shipped and head, nil when they aren't known (then when
// filters nothing); when are the repo's [ship] when globs. A person's request builds whatever
// failed before; otherwise an attempt that ended at head (failed, or built and pinned) is not
// tried again, and nothing starts while a build runs.
func Next(rec Record, head string, changed []string, when []string) Decision {
	switch {
	case rec.Building():
		return Decision{}
	case rec.Request != nil:
		sha := rec.Request.SHA
		if sha == "" {
			sha = head
		}
		if sha == "" {
			return Decision{}
		}
		return Decision{Step: Build, SHA: sha, Reason: "requested"}
	case head == "" || head == rec.Shipped:
		return Decision{}
	case rec.Attempt != nil && rec.Attempt.SHA == head && rec.Attempt.Outcome != Building:
		// Built or failed at head already: never again on its own, even when Shipped is elsewhere.
		return Decision{}
	case rec.Shipped == "":
		return Decision{Step: Build, SHA: head, Reason: "first ship"}
	}
	if len(when) > 0 && changed != nil && !slices.ContainsFunc(changed, func(f string) bool {
		return slices.ContainsFunc(when, func(g string) bool { return touches.Match(g, f) })
	}) {
		return Decision{Step: Skip, SHA: head, Reason: "no change matches when"}
	}
	return Decision{Step: Build, SHA: head, Reason: "the default branch moved"}
}

// needsChanged reports whether Next reads changed for rec at head: only a move past a shipped
// commit that nothing else decides.
func needsChanged(rec Record, head string) bool {
	return !rec.Building() && rec.Request == nil && rec.Shipped != "" && head != "" && head != rec.Shipped &&
		(rec.Attempt == nil || rec.Attempt.SHA != head)
}

// DeliveryDue reports whether rec's pending delivery is due at now and not already being tried.
func DeliveryDue(rec Record, now time.Time) bool {
	d := rec.Delivery
	return d != nil && d.Started.IsZero() && !now.Before(d.Next)
}

// Delivery backoff after a failed try: BackoffBase, doubling per failure up to BackoffMax.
const (
	BackoffBase = time.Minute
	BackoffMax  = 15 * time.Minute
)

// Backoff is how long a delivery waits after its nth failed try.
func Backoff(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	return min(BackoffBase<<min(n-1, 10), BackoffMax)
}

// SkipTo records sha as shipped without a build (Decision Skip), and logs it.
func SkipTo(data, repo, sha string, now time.Time) error {
	skipped := false
	_, err := Update(data, repo, func(r *Record) error {
		if r.Building() || r.Shipped == sha {
			return nil
		}
		r.Shipped, r.ShippedAt, skipped = sha, now.UTC(), true
		return nil
	})
	if err != nil || !skipped {
		return err
	}
	return Log(data, repo, "skipped "+short(sha)+": no change matches when")
}
