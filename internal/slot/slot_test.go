package slot_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Charg/rotor/internal/slot"
)

func TestFreeLowest(t *testing.T) {
	n, err := slot.Free(context.Background(), 3, 6, nil, nil)
	if err != nil || n != 3 {
		t.Fatalf("Free = %d, %v; want 3", n, err)
	}
}

func TestFreeSkipsClaimed(t *testing.T) {
	n, err := slot.Free(context.Background(), 1, 4, []int{1, 2}, nil)
	if err != nil || n != 3 {
		t.Fatalf("Free = %d, %v; want 3", n, err)
	}
}

func TestFreeSkipsBusy(t *testing.T) {
	var probed []int
	busy := func(_ context.Context, n int) (bool, error) {
		probed = append(probed, n)
		return n == 2, nil
	}
	n, err := slot.Free(context.Background(), 1, 4, []int{1}, busy)
	if err != nil || n != 3 {
		t.Fatalf("Free = %d, %v; want 3", n, err)
	}
	if len(probed) != 2 || probed[0] != 2 || probed[1] != 3 {
		t.Fatalf("probed %v, want [2 3] (claimed slots never probed)", probed)
	}
}

func TestFreeSkipsProbeError(t *testing.T) {
	busy := func(_ context.Context, n int) (bool, error) {
		if n == 1 {
			return false, errors.New("docker down")
		}
		return false, nil
	}
	n, err := slot.Free(context.Background(), 1, 4, nil, busy)
	if err != nil || n != 2 {
		t.Fatalf("Free = %d, %v; want 2", n, err)
	}
}

func TestFreeNone(t *testing.T) {
	busy := func(context.Context, int) (bool, error) { return true, nil }
	if _, err := slot.Free(context.Background(), 1, 3, []int{1}, busy); !errors.Is(err, slot.ErrNone) {
		t.Fatalf("Free err = %v, want ErrNone", err)
	}
	if got := slot.FreeCount(context.Background(), 1, 3, []int{1}, busy, 0); got != 0 {
		t.Fatalf("FreeCount = %d, want 0", got)
	}
}

func TestFreeCount(t *testing.T) {
	busy := func(_ context.Context, n int) (bool, error) { return n == 4, nil }
	ctx := context.Background()
	if got := slot.FreeCount(ctx, 1, 5, []int{2}, busy, 0); got != 3 {
		t.Fatalf("FreeCount = %d, want 3", got)
	}
	if got := slot.FreeCount(ctx, 1, 5, []int{2}, busy, 2); got != 2 {
		t.Fatalf("FreeCount limit 2 = %d, want 2", got)
	}
}

func TestClaimReleaseList(t *testing.T) {
	data := t.TempDir()
	r := slot.Record{Slot: 2, Repo: "web", Worktree: "/wt/00001", Job: "00001"}
	if err := slot.Claim(data, r); err != nil {
		t.Fatal(err)
	}
	if err := slot.Claim(data, slot.Record{Slot: 2, Worktree: "/wt/00002"}); !errors.Is(err, slot.ErrClaimed) {
		t.Fatalf("second Claim err = %v, want ErrClaimed", err)
	}
	recs, err := slot.List(data)
	if err != nil || len(recs) != 1 || recs[0] != r {
		t.Fatalf("List = %+v, %v", recs, err)
	}
	if got, ok := slot.Find(recs, "/wt/00001"); !ok || got != r {
		t.Fatalf("Find = %+v, %v", got, ok)
	}
	if got := slot.Of(data, "/wt/00001"); got != 2 {
		t.Fatalf("Of = %d, want 2", got)
	}
	if err := slot.Release(data, 2); err != nil {
		t.Fatal(err)
	}
	if err := slot.Release(data, 2); err != nil {
		t.Fatalf("Release of a free slot: %v", err)
	}
	if recs, _ := slot.List(data); len(recs) != 0 {
		t.Fatalf("List after release = %+v", recs)
	}
	if entries, _ := os.ReadDir(filepath.Dir(slot.Path(data, 2))); len(entries) != 0 {
		t.Fatalf("left behind %v", entries)
	}
}

func TestFindSymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := slot.Find([]slot.Record{{Slot: 1, Worktree: link}}, real); !ok {
		t.Fatal("Find missed a worktree through a symlink")
	}
}

func TestTakeConcurrent(t *testing.T) {
	data := t.TempDir()
	var wg sync.WaitGroup
	got := make([]int, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Go(func() {
			r, err := slot.Take(context.Background(), data, 1, 3, nil, slot.Record{Job: "x"})
			got[i], errs[i] = r.Slot, err
		})
	}
	wg.Wait()
	seen := map[int]bool{}
	none := 0
	for i := range 4 {
		switch {
		case errors.Is(errs[i], slot.ErrNone):
			none++
		case errs[i] != nil:
			t.Fatal(errs[i])
		case seen[got[i]]:
			t.Fatalf("slot %d taken twice", got[i])
		default:
			seen[got[i]] = true
		}
	}
	if none != 1 || len(seen) != 3 {
		t.Fatalf("taken %v, %d without one", seen, none)
	}
}
