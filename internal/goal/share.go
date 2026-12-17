package goal

import (
	"cmp"
	"slices"
)

// AdHoc is the implicit goal of the jobs that belong to no running goal, in Weights and Shares.
const AdHoc = ""

// Holding reports whether goal slug is held, and why (its Hold). An empty slug (an ad-hoc job's)
// or a goal that doesn't exist is not held.
func Holding(data, slug string) (Hold, bool, error) {
	if slug == "" || !Exists(data, slug) {
		return "", false, nil
	}
	g, err := Load(data, slug)
	if err != nil {
		return "", false, err
	}
	return g.Hold, g.Status == Held, nil
}

// Shared reports whether a goal in status s counts toward a share of max_workers: active, held
// or confirm. A draft, done or abandoned goal's jobs count as ad hoc.
func (s Status) Shared() bool { return s == Active || s == Held || s == Confirm }

// ShareWeight is the goal's weight in Shares: its weight field, 1 when unset or not positive.
func (g *Goal) ShareWeight() int {
	if g.Weight <= 0 {
		return 1
	}
	return g.Weight
}

// Weights are the weights Shares splits max_workers by: each goal whose status is Shared, by
// slug, and AdHoc with adhoc (config's adhoc_weight). It is nil when no goal is Shared: then
// nothing is shared and dispatch is as without goals.
func Weights(goals []*Goal, adhoc int) map[string]int {
	var out map[string]int
	for _, g := range goals {
		if !g.Status.Shared() {
			continue
		}
		if out == nil {
			out = map[string]int{AdHoc: max(adhoc, 0)}
		}
		out[g.Slug] = g.ShareWeight()
	}
	return out
}

// Shares splits max worker slots between goals by weight (weight/Σweights of max), rounding by the
// largest remainder so the shares add up to max; ties go to the heavier goal, then by name (AdHoc
// first). A goal of weight 0, or whose share rounds to 0, gets none of its own and only borrows.
func Shares(max int, weight map[string]int) map[string]int {
	total := 0
	names := make([]string, 0, len(weight))
	for name, w := range weight {
		if w > 0 {
			total += w
			names = append(names, name)
		}
	}
	out := map[string]int{}
	for name := range weight {
		out[name] = 0
	}
	if total == 0 || max <= 0 {
		return out
	}
	type rem struct {
		name string
		r    int
	}
	rems := make([]rem, 0, len(names))
	given := 0
	for _, name := range names {
		n := max * weight[name] / total
		out[name] = n
		given += n
		rems = append(rems, rem{name, max * weight[name] % total})
	}
	slices.SortFunc(rems, func(a, b rem) int {
		if c := cmp.Compare(b.r, a.r); c != 0 {
			return c
		}
		if c := cmp.Compare(weight[b.name], weight[a.name]); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})
	for i := 0; given < max; i++ {
		out[rems[i%len(rems)].name]++
		given++
	}
	return out
}
