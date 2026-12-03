package action

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/Charg/rotor/internal/feature"
	"github.com/Charg/rotor/internal/review"
)

// Opener opens a URL in the browser. BrowserOpener is the real one; tests use fakes.
type Opener interface {
	Open(ctx context.Context, url string) error
}

// BrowserOpener opens URLs with xdg-open, or open on macOS.
type BrowserOpener struct{}

// Open runs the platform's opener on url.
func (BrowserOpener) Open(ctx context.Context, url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	if out, err := exec.CommandContext(ctx, name, url).CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, url, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// PRURL is f's PR, given snap, its PR snapshot (if ok): the one recorded on the feature, else the
// snapshot's (a bounced feature forgets its PR until the next review adopts it again). It is ""
// when there is none.
func PRURL(f *feature.Feature, snap review.PRSnapshot, ok bool) string {
	if f.PR != "" || !ok {
		return f.PR
	}
	return snap.URL
}

// OpenPR opens url, feature f's PR, with o. It refuses a feature with no PR.
func OpenPR(ctx context.Context, o Opener, f *feature.Feature, url string) (string, error) {
	if url == "" {
		return "", fmt.Errorf("feature %s has no PR", f.ID())
	}
	if err := o.Open(ctx, url); err != nil {
		return "", err
	}
	return "opened " + url, nil
}
