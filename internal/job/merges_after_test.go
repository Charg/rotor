package job_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/job"
)

func parseSpec(t *testing.T, serial int, fm string) *job.Job {
	t.Helper()
	f, err := job.Parse(serial, "s", "/d", "/d/spec.md", []byte("---\n"+fm+"---\n# T\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestParseMergesAfter(t *testing.T) {
	f := parseSpec(t, 3, "status: draft\nmerges_after: [\"00001\", \"2\"]\n")
	if len(f.MergesAfter) != 2 || f.MergesAfter[0] != 1 || f.MergesAfter[1] != 2 {
		t.Fatalf("merges_after = %v", f.MergesAfter)
	}
	f.SetMergesAfter([]int{5})
	out, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "merges_after: [\"00005\"]") {
		t.Errorf("marshalled:\n%s", out)
	}
}

func TestCheckMergesAfter(t *testing.T) {
	one := parseSpec(t, 1, "status: draft\n")
	two := parseSpec(t, 2, "status: draft\nblocked_by: [\"00003\"]\n")
	four := parseSpec(t, 4, "status: draft\nmerges_after: [\"00003\"]\n")
	for _, tt := range []struct{ name, fm, want string }{
		{"valid", "status: draft\nmerges_after: [\"00001\"]\n", ""},
		{"none", "status: draft\n", ""},
		{"itself", "status: draft\nmerges_after: [\"00003\"]\n", "merges after itself"},
		{"missing", "status: draft\nmerges_after: [\"00009\"]\n", "00009, which doesn't exist"},
		{"also blocked", "status: draft\nblocked_by: [\"00001\"]\nmerges_after: [\"00001\"]\n", "both blocked_by and merges_after"},
		{"cycle with blocked_by", "status: draft\nmerges_after: [\"00002\"]\n", "cycle (00003 → 00002 → 00003)"},
		{"cycle through merges_after", "status: draft\nblocked_by: [\"00004\"]\n", "cycle (00003 → 00004 → 00003)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := parseSpec(t, 3, tt.fm)
			err := job.CheckMergesAfter(f, []*job.Job{one, two, f, four})
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}
