package cost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Load reads job serial's digest under root; the error wraps os.ErrNotExist when there is none.
func Load(root string, serial int) (Digest, error) {
	data, err := os.ReadFile(DigestPath(root, serial))
	if err != nil {
		return Digest{}, err
	}
	var d Digest
	if err := json.Unmarshal(data, &d); err != nil {
		return Digest{}, fmt.Errorf("%s: %w", DigestPath(root, serial), err)
	}
	return d, nil
}

// Serials lists the jobs that have a digest under root, in order.
func Serials(root string) ([]int, error) {
	ents, err := os.ReadDir(filepath.Join(root, Dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || len(name) != 5 || e.IsDir() {
			continue
		}
		if n, err := strconv.Atoi(name); err == nil {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Row is one job in Stats, or their total.
type Row struct {
	Serial  int     `json:"serial,omitempty"`
	Slug    string  `json:"slug,omitempty"`
	Kind    string  `json:"kind,omitempty"`
	Tickets int     `json:"tickets"`
	Worker  float64 `json:"worker"`
	Grader  float64 `json:"grader"`
	// Review is code review's cost: its reviewers and judge.
	Review float64 `json:"review"`
	Total  float64 `json:"total"`
	Tokens Tokens  `json:"tokens"`
}

// KindSummary sums the jobs of one kind.
type KindSummary struct {
	Kind    string  `json:"kind"`
	Jobs    int     `json:"jobs"`
	Dollars float64 `json:"dollars"`
	PerJob  float64 `json:"per_job"`
}

// Stats sums cost digests (`rotor stats`).
type Stats struct {
	Jobs  []Row         `json:"jobs"`
	Total Row           `json:"total"`
	Kinds []KindSummary `json:"kinds"`
	// Skipped are the jobs asked for that have no digest.
	Skipped []int `json:"skipped,omitempty"`
}

// Sum is the Stats of ds, one row each in order, with skipped carried over.
func Sum(ds []Digest, skipped []int) Stats {
	s := Stats{Jobs: []Row{}, Kinds: []KindSummary{}, Skipped: skipped}
	kinds := map[string]*KindSummary{}
	for _, d := range ds {
		r := Row{
			Serial: d.Serial, Slug: d.Slug, Kind: d.Kind, Tickets: d.Tickets,
			Worker: d.Totals.Roles[RoleWorker].Dollars.Total, Grader: d.Totals.Roles[RoleGrader].Dollars.Total,
			Review: d.Totals.Roles[RoleReviewer].Dollars.Total + d.Totals.Roles[RoleJudge].Dollars.Total,
			Total:  d.Totals.All.Dollars.Total, Tokens: d.Totals.All.Tokens,
		}
		s.Jobs = append(s.Jobs, r)
		t := &s.Total
		t.Tickets += r.Tickets
		t.Worker += r.Worker
		t.Grader += r.Grader
		t.Review += r.Review
		t.Total += r.Total
		t.Tokens = t.Tokens.Add(r.Tokens)
		k := kinds[d.Kind]
		if k == nil {
			k = &KindSummary{Kind: d.Kind}
			kinds[d.Kind] = k
		}
		k.Jobs++
		k.Dollars += r.Total
	}
	for _, k := range kinds {
		k.PerJob = k.Dollars / float64(k.Jobs)
		s.Kinds = append(s.Kinds, *k)
	}
	slices.SortFunc(s.Kinds, func(a, b KindSummary) int { return strings.Compare(a.Kind, b.Kind) })
	return s
}
