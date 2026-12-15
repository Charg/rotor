package action

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/Charg/rotor/internal/job"
	"github.com/Charg/rotor/internal/merge"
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

// PRURL is f's PR, given snap, its PR snapshot (if ok): the one recorded on the job, else the
// snapshot's (a bounced job forgets its PR until the next review adopts it again). It is ""
// when there is none.
func PRURL(f *job.Job, snap merge.PRSnapshot, ok bool) string {
	if f.PR != "" || !ok {
		return f.PR
	}
	return snap.URL
}

// RefLink is one of a job's tracker refs with the URL it opens ("" for a key when the project
// has no [tracker] url).
type RefLink struct {
	job.Ref
	URL string
}

// Refs lists job f's tracker refs, closes first, each with its URL through job.RefURL and
// urlTemplate, the project's [tracker] url (cfg.Tracker.URL). It is what rotor job refs prints and
// what OpenRefs opens.
func Refs(f *job.Job, urlTemplate string) []RefLink {
	refs := f.TrackerRefs()
	out := make([]RefLink, len(refs))
	for i, r := range refs {
		out[i] = RefLink{Ref: r, URL: job.RefURL(r.Ref, urlTemplate)}
	}
	return out
}

// OpenRefs opens each of job f's tracker refs (Refs) with o (board key t, rotor job refs
// --open). It refuses a job with none, and names a key it can't open for want of a [tracker]
// url after opening the rest.
func OpenRefs(ctx context.Context, o Opener, f *job.Job, urlTemplate string) (string, error) {
	links := Refs(f, urlTemplate)
	if len(links) == 0 {
		return "", fmt.Errorf("job %s has no tracker refs", f.ID())
	}
	var opened []string
	var errs []error
	for _, l := range links {
		if l.URL == "" {
			errs = append(errs, fmt.Errorf("%s %s: no [tracker] url to open a key with", l.Field, l.Ref.Ref))
			continue
		}
		if err := o.Open(ctx, l.URL); err != nil {
			errs = append(errs, err)
			continue
		}
		opened = append(opened, l.URL)
	}
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	return "opened " + strings.Join(opened, ", "), nil
}

// OpenPR opens url, job f's PR, with o. It refuses a job with no PR.
func OpenPR(ctx context.Context, o Opener, f *job.Job, url string) (string, error) {
	if url == "" {
		return "", fmt.Errorf("job %s has no PR", f.ID())
	}
	if err := o.Open(ctx, url); err != nil {
		return "", err
	}
	return "opened " + url, nil
}
