package action_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
)

type recordOpener struct {
	urls []string
	err  error
}

func (o *recordOpener) Open(_ context.Context, url string) error {
	o.urls = append(o.urls, url)
	return o.err
}

func TestPRURL(t *testing.T) {
	snap := merge.PRSnapshot{URL: "https://github.com/o/r/pull/2"}
	for _, tc := range []struct {
		recorded string
		ok       bool
		want     string
	}{
		{"https://github.com/o/r/pull/1", true, "https://github.com/o/r/pull/1"},
		{"", true, "https://github.com/o/r/pull/2"},
		{"", false, ""},
	} {
		f := &job.Job{Serial: 1, PR: tc.recorded}
		if got := action.PRURL(f, snap, tc.ok); got != tc.want {
			t.Errorf("PRURL(%q, ok %v) = %q, want %q", tc.recorded, tc.ok, got, tc.want)
		}
	}
}

func TestOpenPR(t *testing.T) {
	f := &job.Job{Serial: 1}
	o := &recordOpener{}
	if _, err := action.OpenPR(t.Context(), o, f, ""); err == nil || !strings.Contains(err.Error(), "has no PR") || len(o.urls) != 0 {
		t.Fatalf("no PR: err %v, opened %q", err, o.urls)
	}
	text, err := action.OpenPR(t.Context(), o, f, "https://github.com/o/r/pull/1")
	if err != nil || text != "opened https://github.com/o/r/pull/1" || len(o.urls) != 1 {
		t.Fatalf("open: %q, %v, opened %q", text, err, o.urls)
	}
	o.err = errors.New("no browser")
	if _, err := action.OpenPR(t.Context(), o, f, "https://github.com/o/r/pull/1"); err == nil {
		t.Fatal("opener failure not reported")
	}
}

func TestOpenRefs(t *testing.T) {
	const tmpl = "https://linear.app/acme/issue/{key}"
	f := &job.Job{Serial: 1, Refs: []string{"LIN-1", "https://x.example/9"}, Closes: []string{"LIN-2"}}
	o := &recordOpener{}
	text, err := action.OpenRefs(t.Context(), o, f, tmpl)
	want := []string{"https://linear.app/acme/issue/LIN-2", "https://linear.app/acme/issue/LIN-1", "https://x.example/9"}
	if err != nil || !slices.Equal(o.urls, want) || text != "opened "+strings.Join(want, ", ") {
		t.Fatalf("open: %q, %v, opened %q", text, err, o.urls)
	}
	links := action.Refs(f, tmpl)
	if len(links) != 3 || links[0].Field != job.FieldCloses || links[0].URL != want[0] || links[2].URL != "https://x.example/9" {
		t.Fatalf("Refs = %+v", links)
	}

	o = &recordOpener{}
	if _, err := action.OpenRefs(t.Context(), o, &job.Job{Serial: 1}, tmpl); err == nil || !strings.Contains(err.Error(), "has no tracker refs") || len(o.urls) != 0 {
		t.Fatalf("no refs: err %v, opened %q", err, o.urls)
	}

	// A key with no [tracker] url is named; the URLs still open.
	o = &recordOpener{}
	if _, err := action.OpenRefs(t.Context(), o, f, ""); err == nil || !strings.Contains(err.Error(), "closes LIN-2") ||
		!slices.Equal(o.urls, []string{"https://x.example/9"}) {
		t.Fatalf("no tracker: err %v, opened %q", err, o.urls)
	}
}
