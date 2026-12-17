package cost_test

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/cost"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestSummarizeCountsEachMessageOnce(t *testing.T) {
	s, err := cost.Summarize("testdata/opus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// msg_1 is split over two lines repeating its usage; the <synthetic> message isn't a request.
	if s.Requests != 2 {
		t.Fatalf("Requests = %d, want 2", s.Requests)
	}
	want := cost.Tokens{Input: 15, CacheRead: 4000, CacheWrite5m: 400, CacheWrite1h: 2000, Output: 150}
	if s.Tokens != want {
		t.Fatalf("Tokens = %+v, want %+v", s.Tokens, want)
	}
	if s.FirstPrefix != 10+1000+2000 {
		t.Errorf("FirstPrefix = %d, want 3010", s.FirstPrefix)
	}
	if s.MaxContext != 5+3000+400 {
		t.Errorf("MaxContext = %d, want 3405", s.MaxContext)
	}
	if s.Compactions != 1 {
		t.Errorf("Compactions = %d, want 1", s.Compactions)
	}
	if s.Model != "claude-opus-5-5" {
		t.Errorf("Model = %q", s.Model)
	}
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if !s.Start.Equal(start) || !s.End.Equal(start.Add(3*time.Minute)) {
		t.Errorf("Start, End = %v, %v", s.Start, s.End)
	}
	// Opus: $4 input, $0.20 cache read, $5 5-minute write, $8 1-hour write, $20 output per Mtok.
	d := s.Dollars
	if !near(d.Input, 15*4e-6) || !near(d.CacheRead, 4000*0.2e-6) || !near(d.CacheWrite5m, 400*5e-6) ||
		!near(d.CacheWrite1h, 2000*8e-6) || !near(d.Output, 150*20e-6) || !near(d.Total, 0.02186) {
		t.Errorf("Dollars = %+v", d)
	}
	if s.Unpriced != 0 {
		t.Errorf("Unpriced = %d", s.Unpriced)
	}
}

func TestSummarizePricesEachRequestByItsModel(t *testing.T) {
	s, err := cost.Summarize("testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// One Mtok of each type. Haiku: 0.10 + 0.005 cache read + 0.125 5-minute write + 0.50.
	// Opus: 4 + 8 1-hour write + 20.
	want := cost.Dollars{Input: 4.10, CacheRead: 0.005, CacheWrite5m: 0.125, CacheWrite1h: 8, Output: 20.5}
	d := s.Dollars
	if !near(d.Input, want.Input) || !near(d.CacheRead, want.CacheRead) || !near(d.CacheWrite5m, want.CacheWrite5m) ||
		!near(d.CacheWrite1h, want.CacheWrite1h) || !near(d.Output, want.Output) || !near(d.Total, 32.73) {
		t.Fatalf("Dollars = %+v, want %+v (total 32.73)", d, want)
	}
	if s.Model != "claude-haiku-5-5" || s.Requests != 2 {
		t.Errorf("Model, Requests = %q, %d", s.Model, s.Requests)
	}
}

func TestSummarizeUnknownModelCountsTokensOnly(t *testing.T) {
	s, err := cost.Summarize("testdata/unknown.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// No cache_creation breakdown: the write counts as 5-minute.
	want := cost.Tokens{Input: 7, CacheRead: 8, CacheWrite5m: 9, Output: 10}
	if s.Tokens != want {
		t.Fatalf("Tokens = %+v, want %+v", s.Tokens, want)
	}
	if s.Dollars != (cost.Dollars{}) || s.Unpriced != 1 {
		t.Fatalf("Dollars, Unpriced = %+v, %d; want none, 1", s.Dollars, s.Unpriced)
	}
}

func TestPriceOfSuffixedModel(t *testing.T) {
	if p, ok := cost.PriceOf("claude-opus-5-5-20261101"); !ok || p.Input != 4 {
		t.Fatalf("PriceOf = %+v, %v", p, ok)
	}
	if _, ok := cost.PriceOf("gpt-9"); ok {
		t.Fatal("PriceOf(gpt-9) priced")
	}
}

func TestFind(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	id := "0b8e5f3c-1111-4222-8333-444455556666"
	want := filepath.Join(dir, "projects", "-home-x-wt-00001", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := cost.Find(id)
	if err != nil || got != want {
		t.Fatalf("Find = %q, %v; want %q", got, err, want)
	}
	if _, err := cost.Find("9b8e5f3c-1111-4222-8333-444455556666"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("Find(missing) = %v, want ErrNoTranscript", err)
	}
	if _, err := cost.Find("*"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("Find(*) = %v, want ErrNoTranscript", err)
	}
}

// transcript writes an empty transcript for session id under dir's project directory project and
// returns its path.
func transcript(t testing.TB, dir, project, id string) string {
	t.Helper()
	p := filepath.Join(dir, "projects", project, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProjectDir(t *testing.T) {
	if got := cost.ProjectDir("/home/x/code/rotor-wt.d/00_89"); got != "-home-x-code-rotor-wt-d-00-89" {
		t.Fatalf("ProjectDir = %q", got)
	}
}

func TestFindHinted(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	cwd := "/home/x/wt/00001"
	hinted := transcript(t, dir, cost.ProjectDir(cwd), "0b8e5f3c-1111-4222-8333-444455556666")
	// A copy in a directory the glob would reach first loses to the hinted one.
	transcript(t, dir, "-a-first", "0b8e5f3c-1111-4222-8333-444455556666")
	elsewhere := transcript(t, dir, "-home-x-other", "1b8e5f3c-1111-4222-8333-444455556666")

	if got, err := cost.FindHinted(cwd, "0b8e5f3c-1111-4222-8333-444455556666"); err != nil || got != hinted {
		t.Fatalf("FindHinted(hinted) = %q, %v; want %q", got, err, hinted)
	}
	if got, err := cost.FindHinted(cwd, "1b8e5f3c-1111-4222-8333-444455556666"); err != nil || got != elsewhere {
		t.Fatalf("FindHinted(fallback) = %q, %v; want %q", got, err, elsewhere)
	}
	if _, err := cost.FindHinted(cwd, "9b8e5f3c-1111-4222-8333-444455556666"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("FindHinted(missing) = %v, want ErrNoTranscript", err)
	}
	if _, err := cost.FindHinted(cwd, "../x"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("FindHinted(../x) = %v, want ErrNoTranscript", err)
	}
	// $CLAUDE_CONFIG_DIR is honoured: another config directory has none of them.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if _, err := cost.FindHinted(cwd, "0b8e5f3c-1111-4222-8333-444455556666"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("FindHinted(other config dir) = %v, want ErrNoTranscript", err)
	}
}

func TestIndexListsOnce(t *testing.T) {
	dir := t.TempDir()
	ids := []string{
		"0b8e5f3c-1111-4222-8333-444455556666",
		"1b8e5f3c-1111-4222-8333-444455556666",
		"2b8e5f3c-1111-4222-8333-444455556666",
	}
	transcript(t, dir, "-home-x-wt-00001", ids[0])
	transcript(t, dir, "-home-x-wt-00002", ids[1])
	transcript(t, dir, "-home-x-wt-00002", ids[2])
	transcript(t, dir, "-home-x-wt-00003", ids[2]) // FindIn takes the first in name order
	if err := os.WriteFile(filepath.Join(dir, "projects", "stray"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	x := cost.NewIndex(dir)
	for _, id := range ids {
		want, err := cost.FindIn(dir, id)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := x.Find(id); err != nil || got != want {
			t.Fatalf("Index.Find(%s) = %q, %v; want %q", id, got, err, want)
		}
	}
	if _, err := x.Find("9b8e5f3c-1111-4222-8333-444455556666"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("Index.Find(missing) = %v, want ErrNoTranscript", err)
	}
	if _, err := x.Find("*"); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("Index.Find(*) = %v, want ErrNoTranscript", err)
	}
	if n := x.Listings(); n != 1 {
		t.Fatalf("Listings = %d, want 1", n)
	}
	// No projects/ at all: every session is missing.
	if _, err := cost.NewIndex(t.TempDir()).Find(ids[0]); !errors.Is(err, cost.ErrNoTranscript) {
		t.Fatalf("Index.Find(no projects) = %v, want ErrNoTranscript", err)
	}
}

// BenchmarkFind resolves 50 sessions among 500 project directories with a glob per session (FindIn)
// and through one listing (Index).
func BenchmarkFind(b *testing.B) {
	dir := b.TempDir()
	var ids []string
	for i := range 500 {
		id := fmt.Sprintf("%08d-1111-4222-8333-444455556666", i)
		transcript(b, dir, fmt.Sprintf("-home-x-wt-%05d", i), id)
		if i%10 == 0 {
			ids = append(ids, id)
		}
	}
	b.Run("glob", func(b *testing.B) {
		for b.Loop() {
			for _, id := range ids {
				if _, err := cost.FindIn(dir, id); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("index", func(b *testing.B) {
		for b.Loop() {
			x := cost.NewIndex(dir)
			for _, id := range ids {
				if _, err := x.Find(id); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
}
