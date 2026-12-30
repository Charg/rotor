package board

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/director"
	"github.com/Charg/rotor/internal/events"
	"github.com/Charg/rotor/internal/goal"
	"github.com/Charg/rotor/internal/job"
)

// GoalInfo is one goal as the board knows it (Files.Goals): its goal.md, its live spend, its
// measure history and its director's records.
type GoalInfo struct {
	Goal *goal.Goal
	// Spend is what the goal's jobs and ticks have spent, in dollars (cost.GoalSpend), and
	// SpendErr why it couldn't be read. A draft goal has spent nothing and isn't read; Load reads
	// no goal's.
	Spend    float64
	SpendErr string
	// Measures is its measure history, oldest first, err points included (goal.Measures).
	Measures []goal.Point
	// Tick is its director's latest tick record (director.TickPath), nil before its first tick.
	Tick *director.TickRecord
	// Ticks are its collected ticks' logs (director.TickLogPath), newest first.
	Ticks []director.TickLog
}

// loadGoals reads every goal under data with what the board shows of it, its spend through cache
// (nil: not read). A goal.md that doesn't
// parse, or a record that doesn't, is an error beside the rest.
func loadGoals(data string, jobs []*job.Job, evs []events.Event, cache *cost.SpendCache) ([]GoalInfo, []error) {
	goals, problems, err := goal.List(data)
	if err != nil {
		return nil, []error{err}
	}
	var errs []error
	for _, p := range problems {
		errs = append(errs, p)
	}
	out := make([]GoalInfo, 0, len(goals))
	for _, g := range goals {
		gi := GoalInfo{Goal: g}
		if cache != nil && g.Status != goal.Draft {
			sp, err := cost.GoalSpend(evs, cost.Goal{Slug: g.Slug, Jobs: job.GoalSerials(jobs, g.Slug)}, cache)
			if err != nil {
				gi.SpendErr = err.Error()
			} else {
				gi.Spend = sp.Dollars()
			}
		}
		if gi.Measures, err = goal.Measures(data, g.Slug); err != nil {
			errs = append(errs, err)
		}
		switch rec, ok, err := director.ReadTick(data, g.Slug); {
		case err != nil:
			errs = append(errs, err)
		case ok:
			gi.Tick = &rec
		}
		if gi.Ticks, err = readTickLogs(data, g.Slug); err != nil {
			errs = append(errs, err)
		}
		out = append(out, gi)
	}
	return out, errs
}

// readTickLogs reads goal slug's collected ticks (state/director/<slug>/ticks/), newest first.
func readTickLogs(data, slug string) ([]director.TickLog, error) {
	paths, err := filepath.Glob(filepath.Join(data, goal.StateDir, slug, "ticks", "*.json"))
	if err != nil {
		return nil, err
	}
	var out []director.TickLog
	var errs []error
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var t director.TickLog
		if err := json.Unmarshal(b, &t); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b director.TickLog) int { return cmp.Compare(b.N, a.N) })
	return out, errors.Join(errs...)
}
