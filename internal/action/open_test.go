package action_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/action"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/review"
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
	snap := review.PRSnapshot{URL: "https://github.com/o/r/pull/2"}
	for _, tc := range []struct {
		recorded string
		ok       bool
		want     string
	}{
		{"https://github.com/o/r/pull/1", true, "https://github.com/o/r/pull/1"},
		{"", true, "https://github.com/o/r/pull/2"},
		{"", false, ""},
	} {
		f := &feature.Feature{Serial: 1, PR: tc.recorded}
		if got := action.PRURL(f, snap, tc.ok); got != tc.want {
			t.Errorf("PRURL(%q, ok %v) = %q, want %q", tc.recorded, tc.ok, got, tc.want)
		}
	}
}

func TestOpenPR(t *testing.T) {
	f := &feature.Feature{Serial: 1}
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
