package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/ship"
)

// ShipHook builds and delivers repos' default branches (ship.Hook does it).
type ShipHook interface {
	// Observe gathers repo rc's ship facts.
	Observe(ctx context.Context, rc config.Config) ship.Facts
	// LaneBusy reports whether a build or delivery holds the project's lane.
	LaneBusy() (bool, error)
	// Start starts a build of sha of repo, or with deliver the delivery of its kept build, in a
	// terminal of its own, and returns without waiting for it.
	Start(ctx context.Context, repo, sha string, deliver bool) error
}

// shipFacts gathers the facts of each repo of cfg's project with [ship] on.
func (r *Reconciler) shipFacts(ctx context.Context, s *State) {
	if r.Ship == nil {
		return
	}
	s.Ships = []ship.Facts{}
	for _, repo := range r.Config.ProjectOf().Repos {
		if repo.Config.Ship.Enabled() {
			s.Ships = append(s.Ships, r.Ship.Observe(ctx, repo.Config))
		}
	}
	if len(s.Ships) == 0 {
		return
	}
	busy, err := r.Ship.LaneBusy()
	// A lane that can't be checked counts as busy: better a late build than two at once.
	s.ShipLane = busy || err != nil
}

// planShips plans the ship actions s calls for (step 2c): first a ShipLost for each build or
// delivery whose process ended without a result (the lane free, no live ship terminal of its repo,
// ship.StartingFor after it started); then the first untried delivery of a requested build that
// isn't the shipped commit; then each repo's ship.Next (a skip, or a build while the lane is free);
// then, while the lane is still free, the first due delivery. At most one build or
// delivery starts per pass, and none while one holds the lane or is starting.
func (s State) planShips() []Action {
	var acts []Action
	busy := s.ShipLane
	running := map[string]bool{}
	for _, f := range s.Ships {
		if f.Err != "" {
			continue
		}
		rec := f.Record
		var sha string
		var at time.Time
		switch {
		case rec.Building():
			sha, at = rec.Attempt.SHA, rec.Attempt.Started
		case rec.Delivering():
			sha, at = rec.Delivery.SHA, rec.Delivery.Started
		default:
			continue
		}
		running[f.Repo] = true
		if !s.ShipLane && !s.shipping(f.Repo) && s.Now.Sub(at) >= ship.StartingFor {
			acts = append(acts, Action{Kind: ShipLost, Repo: f.Repo, SHA: sha, Reason: "ended without a result"})
			continue
		}
		busy = true // running, or starting: it holds the lane
	}
	held := func(repo string) bool {
		until, ok := s.ShipBackoff[repo]
		return running[repo] || (ok && s.Now.Before(until))
	}
	// A requested build of a commit other than the shipped one (rotor ship --sha) is delivered
	// before the branch builds again, which would replace its delivery before its first try.
	for _, f := range s.Ships {
		d := f.Record.Delivery
		if busy || f.Err != "" || held(f.Repo) || !ship.DeliveryDue(f.Record, s.Now) || d.Attempts > 0 || d.SHA == f.Record.Shipped {
			continue
		}
		acts = append(acts, Action{Kind: Deliver, Repo: f.Repo, SHA: d.SHA, Reason: "requested build"})
		busy = true
	}
	for _, f := range s.Ships {
		if f.Err != "" || held(f.Repo) {
			continue
		}
		switch d := ship.Next(f.Record, f.Head, f.Changed, f.When); d.Step {
		case ship.Skip:
			acts = append(acts, Action{Kind: ShipSkip, Repo: f.Repo, SHA: d.SHA, Reason: d.Reason})
		case ship.Build:
			if !busy {
				acts = append(acts, Action{Kind: Ship, Repo: f.Repo, SHA: d.SHA, Reason: d.Reason})
				busy = true
			}
		}
	}
	for _, f := range s.Ships {
		if busy {
			break
		}
		if f.Err != "" || held(f.Repo) || !ship.DeliveryDue(f.Record, s.Now) {
			continue
		}
		// A build planned this pass replaces the delivery once it is built.
		if slices.ContainsFunc(acts, func(a Action) bool { return a.Kind == Ship && a.Repo == f.Repo }) {
			continue
		}
		reason := "built"
		if n := f.Record.Delivery.Attempts; n > 0 {
			reason = fmt.Sprintf("retry %d", n)
		}
		acts = append(acts, Action{Kind: Deliver, Repo: f.Repo, SHA: f.Record.Delivery.SHA, Reason: reason})
		busy = true
	}
	return acts
}

// shipping reports whether a live ship terminal works repo.
func (s State) shipping(repo string) bool {
	return slices.ContainsFunc(s.Terminals, func(t hc.Terminal) bool { return t.Ships(repo) })
}

// executeShip carries out a ship action and logs its start or its failure on the repo's ship
// key. A failed start backs the repo off.
func (r *Reconciler) executeShip(ctx context.Context, a Action) error {
	var err error
	data := r.Config.Data
	switch a.Kind {
	case Ship:
		if err = r.Ship.Start(ctx, a.Repo, a.SHA, false); err == nil {
			err = ship.Log(data, a.Repo, "building "+ship.Short(a.SHA)+" ("+a.Reason+")")
		}
	case Deliver:
		if err = r.Ship.Start(ctx, a.Repo, a.SHA, true); err == nil {
			err = ship.Log(data, a.Repo, "delivering "+ship.Short(a.SHA)+" ("+a.Reason+")")
		}
	case ShipSkip:
		err = ship.SkipTo(data, a.Repo, a.SHA, r.now())
	case ShipLost:
		err = ship.MarkLost(data, a.Repo, r.now())
	default:
		err = fmt.Errorf("unknown ship action %q", a.Kind)
	}
	if err != nil && !errors.Is(err, ship.ErrBusy) {
		err = errors.Join(err, ship.Log(data, a.Repo, fmt.Sprintf("%s %s failed: %v", a.Kind, ship.Short(a.SHA), err)))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.shipBackoff == nil {
		r.shipBackoff = map[string]failure{}
	}
	if err == nil || errors.Is(err, ship.ErrBusy) {
		delete(r.shipBackoff, a.Repo)
		return err
	}
	f := r.shipBackoff[a.Repo]
	f.n++
	f.until = r.now().Add(min(backoffBase<<min(f.n-1, 8), backoffMax))
	r.shipBackoff[a.Repo] = f
	return err
}
