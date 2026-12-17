package job

import (
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/ticket"
)

func sj(serial int, status ticket.Status, by ...int) *Job {
	return &Job{Serial: serial, Status: status, SupersededBy: by}
}

func TestResolved(t *testing.T) {
	jobs := []*Job{
		sj(1, ticket.Superseded, 2, 3),
		sj(2, ticket.Done),
		sj(3, ticket.Superseded, 4),
		sj(4, ticket.Merging),
		sj(5, ticket.Superseded), // no replacements
		sj(6, ticket.Superseded, 7),
		sj(7, ticket.Superseded, 6), // a cycle
		sj(8, ticket.Failed),
	}
	get := Getter(jobs)
	for n, want := range map[int]bool{1: false, 2: true, 3: false, 4: false, 5: false, 6: false, 8: false, 9: false} {
		if got := Resolved(n, get); got != want {
			t.Errorf("Resolved(%d) = %v, want %v", n, got, want)
		}
	}
	if got := Replacements(1, get); !slices.Equal(got, []int{2, 4}) {
		t.Errorf("Replacements(1) = %v, want [2 4]", got)
	}
	jobs[3].Status = ticket.Done
	if !Resolved(1, get) || !Resolved(3, get) {
		t.Error("superseded jobs whose replacements are all done don't resolve")
	}
}

// A job reached twice is no cycle: a repeated replacement, or a diamond (one job replacing two
// that replaced the same failed job).
func TestResolvedRepeats(t *testing.T) {
	diamond := Getter([]*Job{
		sj(1, ticket.Superseded, 2, 3),
		sj(2, ticket.Superseded, 4),
		sj(3, ticket.Superseded, 4),
		sj(4, ticket.Merging),
	})
	if Resolved(1, diamond) {
		t.Error("diamond resolved before 00004 is done")
	}
	diamond(4).Status = ticket.Done
	if !Resolved(1, diamond) {
		t.Error("diamond: Resolved(1) = false once 00004 is done")
	}
	dup := Getter([]*Job{sj(1, ticket.Superseded, 2, 2), sj(2, ticket.Done)})
	if !Resolved(1, dup) {
		t.Error("repeated replacement: Resolved(1) = false once 00002 is done")
	}
}

func TestCheckSupersede(t *testing.T) {
	jobs := []*Job{sj(1, ticket.Failed), sj(2, ticket.Draft), sj(3, ticket.Superseded, 1)}
	for _, c := range []struct {
		by   []int
		want string
	}{
		{nil, "--by"},
		{[]int{1}, "itself"},
		{[]int{9}, "no job 00009"},
		{[]int{3}, "superseded by it in turn"},
		{[]int{2}, ""},
	} {
		err := CheckSupersede(1, c.by, jobs)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("CheckSupersede(1, %v) = %v, want %q", c.by, err, c.want)
		}
	}
}

func TestCheckNotSuperseded(t *testing.T) {
	jobs := []*Job{sj(1, ticket.Superseded, 2), sj(2, ticket.Ready)}
	for _, f := range []*Job{{Serial: 4, BlockedBy: []int{1}}, {Serial: 4, MergesAfter: []int{1}}} {
		if err := CheckNotSuperseded(f, jobs); err == nil || !strings.Contains(err.Error(), "superseded by 00002") {
			t.Errorf("CheckNotSuperseded(%v %v) = %v", f.BlockedBy, f.MergesAfter, err)
		}
	}
	if err := CheckNotSuperseded(&Job{Serial: 4, BlockedBy: []int{2}}, jobs); err != nil {
		t.Errorf("a job pointing at the replacement: %v", err)
	}
}
