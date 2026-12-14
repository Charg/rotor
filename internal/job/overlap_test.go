package job_test

import (
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/job"
)

func TestOverlap(t *testing.T) {
	shared := []string{"config.go"}
	for _, tc := range []struct {
		name               string
		mine, theirs, want []string
	}{
		{"none", []string{"a/**"}, []string{"b/**"}, nil},
		{"globs in mine's order", []string{"b/x.go", "c", "a/**"}, []string{"a/y.go", "b/**"}, []string{"b/x.go", "a/**"}},
		{"shared entries dropped on both sides", []string{"config.go", "a"}, []string{"config.go"}, nil},
		{"a broader glob over a shared path still holds", []string{"*.go"}, []string{"config.go", "main.go"}, []string{"*.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := job.Overlap(tc.mine, tc.theirs, shared); !slices.Equal(got, tc.want) {
				t.Fatalf("Overlap = %q, want %q", got, tc.want)
			}
		})
	}
	if got := job.Claimed([]string{"config.go", "a"}, shared); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("Claimed = %q", got)
	}
}
