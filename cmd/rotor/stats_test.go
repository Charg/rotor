package main

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/cost"
	"github.com/Charg/rotor/internal/testutil"
)

// statsProject is a repo with the cost digests of a feature (00003) and a bug (00005).
func statsProject(t *testing.T) string {
	t.Helper()
	repo := testutil.GitRepo(t)
	for _, d := range []cost.Digest{
		{Serial: 3, Slug: "alpha", Kind: "feature", Tickets: 2, Totals: cost.Totals{
			Roles: map[string]cost.Amount{
				cost.RoleWorker:   {Dollars: cost.Dollars{Total: 10}},
				cost.RoleGrader:   {Dollars: cost.Dollars{Total: 2.5}},
				cost.RoleReviewer: {Dollars: cost.Dollars{Total: 1.5}},
				cost.RoleJudge:    {Dollars: cost.Dollars{Total: 0.5}},
			},
			All: cost.Amount{Tokens: cost.Tokens{Input: 100, CacheRead: 2_500_000, Output: 1500}, Dollars: cost.Dollars{Total: 14.5}},
		}},
		{Serial: 5, Slug: "beta", Kind: "bug", Tickets: 0, Totals: cost.Totals{
			Roles: map[string]cost.Amount{
				cost.RoleWorker: {Dollars: cost.Dollars{Total: 3}},
				cost.RoleGrader: {Dollars: cost.Dollars{Total: 1}},
			},
			All: cost.Amount{Tokens: cost.Tokens{Input: 50, CacheWrite1h: 2000, Output: 500}, Dollars: cost.Dollars{Total: 4}},
		}},
	} {
		if _, err := cost.Write(dataDir(t, repo), d); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func TestStatsTable(t *testing.T) {
	repo := statsProject(t)
	out, _, err := run(t, "-C", repo, "stats")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]string{
		{"00003", "alpha", "feature", "2", "$10.00", "$2.50", "$2.00", "$14.50", "100", "2.5M", "0", "0", "1.5k"},
		{"00005", "beta", "bug", "0", "$3.00", "$1.00", "$0.00", "$4.00", "50", "0", "0", "2.0k", "500"},
		{"total", "2", "$13.00", "$3.50", "$2.00", "$18.50", "150", "2.5M", "0", "2.0k", "2.0k"},
		{"bug", "1", "$4.00", "$4.00"},
		{"feature", "1", "$14.50", "$14.50"},
	} {
		if !hasRow(out, want) {
			t.Errorf("no row %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "no cost digest:") {
		t.Errorf("skipped note with nothing skipped:\n%s", out)
	}
}

func hasRow(out string, want []string) bool {
	for line := range strings.SplitSeq(out, "\n") {
		if strings.Join(strings.Fields(line), " ") == strings.Join(want, " ") {
			return true
		}
	}
	return false
}

func TestStatsJSON(t *testing.T) {
	repo := statsProject(t)
	out, _, err := run(t, "-C", repo, "stats", "--json", "00005", "00003")
	if err != nil {
		t.Fatal(err)
	}
	var s cost.Stats
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if len(s.Jobs) != 2 || s.Jobs[0].Serial != 5 || s.Jobs[1].Serial != 3 || s.Jobs[1].Worker != 10 || s.Jobs[1].Tokens.CacheRead != 2_500_000 {
		t.Errorf("jobs = %+v", s.Jobs)
	}
	if s.Total.Total != 18.5 || s.Total.Worker != 13 || s.Total.Grader != 3.5 || s.Total.Review != 2 || s.Total.Tickets != 2 || s.Total.Tokens.Output != 2000 {
		t.Errorf("total = %+v", s.Total)
	}
	want := []cost.KindSummary{{Kind: "bug", Jobs: 1, Dollars: 4, PerJob: 4}, {Kind: "feature", Jobs: 1, Dollars: 14.5, PerJob: 14.5}}
	if len(s.Kinds) != 2 || s.Kinds[0] != want[0] || s.Kinds[1] != want[1] || len(s.Skipped) != 0 {
		t.Errorf("kinds, skipped = %+v, %v", s.Kinds, s.Skipped)
	}
}

func TestStatsSkipsJobsWithoutDigest(t *testing.T) {
	repo := statsProject(t)
	out, _, err := run(t, "-C", repo, "stats", "00003", "00007", "00008")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no cost digest: 00007, 00008") || strings.Contains(out, "beta") || !hasRow(out, []string{"feature", "1", "$14.50", "$14.50"}) {
		t.Errorf("out:\n%s", out)
	}
	out, _, err = run(t, "-C", repo, "stats", "--json", "00007")
	if err != nil {
		t.Fatal(err)
	}
	var s cost.Stats
	if err := json.Unmarshal([]byte(out), &s); err != nil || len(s.Jobs) != 0 || len(s.Skipped) != 1 || s.Skipped[0] != 7 || math.Abs(s.Total.Total) > 0 {
		t.Errorf("json = %+v, %v", s, err)
	}
}

func TestStatsNoDigests(t *testing.T) {
	out, _, err := run(t, "-C", testutil.GitRepo(t), "stats")
	if err != nil || !strings.Contains(out, "no cost digests") {
		t.Errorf("out = %q, %v", out, err)
	}
}
