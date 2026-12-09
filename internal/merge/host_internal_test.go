package merge

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// argsGH records each gh call and answers every one with out.
type argsGH struct {
	out   string
	calls []string
}

func (g *argsGH) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	g.calls = append(g.calls, strings.Join(args, " "))
	if g.out == "" {
		return nil, errors.New("no reply")
	}
	return []byte(g.out), nil
}

// gh api queries github.com unless told the host, so a GHE PR's reviews must be read from its
// own host.
func TestReadReviewsUsesPRHost(t *testing.T) {
	gh := &argsGH{out: `{"data":{"repository":{"pullRequest":{}}}}`}
	w := &Watcher{GH: gh}
	if _, err := w.readReviews(t.Context(), "https://ghe.example.com/acme/widget/pull/7"); err != nil {
		t.Fatal(err)
	}
	if len(gh.calls) != 1 || !strings.HasPrefix(gh.calls[0], "api graphql --hostname ghe.example.com ") {
		t.Fatalf("gh calls %q, want api graphql --hostname ghe.example.com ...", gh.calls)
	}
	if !strings.Contains(gh.calls[0], "-F owner=acme -F name=widget -F number=7") {
		t.Errorf("gh call %q, want owner acme, name widget, number 7", gh.calls[0])
	}
}
