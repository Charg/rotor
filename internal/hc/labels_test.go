package hc_test

import (
	"slices"
	"testing"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/hc/hctest"
)

// A job's terminals are found by LabelJob, and by the label from before the rename.
func TestListJob(t *testing.T) {
	ctx := t.Context()
	fake := hctest.New()
	run := func(labels map[string]string) string {
		term, err := fake.Run(ctx, hc.RunParams{Labels: labels})
		if err != nil {
			t.Fatal(err)
		}
		return term.Address
	}
	current := run(map[string]string{hc.LabelProject: "p", hc.LabelJob: "00001"})
	legacy := run(map[string]string{hc.LabelProject: "p", "rotor.feature": "00001"})
	both := run(map[string]string{hc.LabelProject: "p", hc.LabelJob: "00001", "rotor.feature": "00001"})
	run(map[string]string{hc.LabelProject: "p", hc.LabelJob: "00002"})
	run(map[string]string{hc.LabelProject: "other", hc.LabelJob: "00001"})

	terms, err := hc.ListJob(ctx, fake, hc.ListParams{Labels: map[string]string{hc.LabelProject: "p"}}, "00001")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, term := range terms {
		got = append(got, term.Address)
		if term.Job() != "00001" {
			t.Errorf("%s: Job() = %q", term.Address, term.Job())
		}
	}
	slices.Sort(got)
	want := []string{current, legacy, both}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("ListJob = %v, want %v", got, want)
	}
}

func TestTerminalJob(t *testing.T) {
	for _, tc := range []struct {
		labels map[string]string
		want   string
	}{
		{map[string]string{hc.LabelJob: "00001"}, "00001"},
		{map[string]string{"rotor.feature": "00002"}, "00002"},
		{map[string]string{hc.LabelJob: "00001", "rotor.feature": "00002"}, "00001"},
		{nil, ""},
	} {
		if got := (hc.Terminal{Labels: tc.labels}).Job(); got != tc.want {
			t.Errorf("Job() of %v = %q, want %q", tc.labels, got, tc.want)
		}
	}
}
