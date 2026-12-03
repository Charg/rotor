package review_test

import (
	"strings"
	"testing"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/gitx"
	"github.com/Charg/rotor/internal/review"
	"github.com/Charg/rotor/internal/testutil"
	"github.com/Charg/rotor/internal/ticket"
)

func TestMergeLocalFeature(t *testing.T) {
	cfg := project(t, config.MergeLocal, ticket.Done)
	featureBranch := "rotor/00001-feat"
	testutil.WriteFile(t, cfg.Root, ".scratch/feat-00001/spec.md", "---\nstatus: review\n---\n# The feature\n")
	commitOn(t, cfg.Root, featureBranch, "feature.txt")
	ctx, g, id := t.Context(), gitx.Git{}, ticket.FeatureID(1)

	m, err := review.PrepareLocal(ctx, g, cfg, id)
	if err != nil {
		t.Fatal(err)
	}
	if !m.FastForward || m.Branch != featureBranch || m.Title != "The feature" {
		t.Fatalf("PrepareLocal = %+v, want a fast-forward of %s", m, featureBranch)
	}
	res, err := review.MergeLocal(ctx, g, cfg, id, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Event.Ticket != "00001" || res.Event.To != string(ticket.Done) {
		t.Errorf("event %+v", res.Event)
	}
	f, err := feature.Find(cfg.Root, 1)
	if err != nil {
		t.Fatal(err)
	}
	if f.Status != ticket.Done {
		t.Errorf("feature is %s, want done", f.Status)
	}
	if _, err := review.PrepareLocal(ctx, g, cfg, id); err == nil || !strings.Contains(err.Error(), "feature 00001 is done, not review") {
		t.Errorf("PrepareLocal on a done feature: %v", err)
	}
}
