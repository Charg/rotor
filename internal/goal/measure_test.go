package goal_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/goal"
)

// A history line longer than bufio.Scanner's default 64 KiB still reads.
func TestMeasuresLongLine(t *testing.T) {
	data := t.TempDir()
	long := goal.Point{Err: strings.Repeat("x", 70000)}
	for _, p := range []goal.Point{long, {Passing: 3, Total: 4}} {
		if err := goal.AppendMeasure(data, "g", p); err != nil {
			t.Fatal(err)
		}
	}
	pts, err := goal.Measures(data, "g")
	if err != nil || len(pts) != 2 || pts[0].Err != long.Err {
		t.Fatalf("Measures = %d points, %v", len(pts), err)
	}
	if p, ok, err := goal.LastMeasure(data, "g"); !ok || err != nil || p.Passing != 3 {
		t.Errorf("LastMeasure = %v, %v, %v", p, ok, err)
	}
}
