package job

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// The spec fields that carry tracker refs.
const (
	// FieldCloses lists the external issues a job finishes: its PR says "Fixes <ref>", so the
	// tracker closes them when it merges.
	FieldCloses = "closes"
	// FieldRefs lists the external issues a job relates to; its PR only mentions them.
	FieldRefs = "refs"
)

// KeyPlaceholder, in a tracker's url, is replaced by a ref's key (RefURL).
const KeyPlaceholder = "{key}"

// Ref is one of a job's tracker refs: a key such as LIN-123 or an http(s) URL, as written in the
// spec. Refs are only references: rotor never calls a tracker.
type Ref struct {
	// Field is FieldCloses or FieldRefs.
	Field string
	Ref   string
}

// TrackerRefs lists the job's closes entries, then its refs entries, as written.
func (f *Job) TrackerRefs() []Ref {
	out := make([]Ref, 0, len(f.Closes)+len(f.Refs))
	for _, r := range f.Closes {
		out = append(out, Ref{Field: FieldCloses, Ref: r})
	}
	for _, r := range f.Refs {
		out = append(out, Ref{Field: FieldRefs, Ref: r})
	}
	return out
}

// IsRefURL reports whether ref is an http:// or https:// URL with a host, rather than a key.
func IsRefURL(ref string) bool {
	u, err := url.Parse(ref)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// RefURL is the URL ref opens: ref itself when it is a URL (IsRefURL), else urlTemplate (the
// project's [tracker] url) with KeyPlaceholder replaced by the key; "" for a key without a
// template. It is the only place a ref becomes a URL.
func RefURL(ref, urlTemplate string) string {
	if IsRefURL(ref) {
		return ref
	}
	if urlTemplate == "" {
		return ""
	}
	return strings.ReplaceAll(urlTemplate, KeyPlaceholder, url.PathEscape(ref))
}

// CheckRefs refuses f's refs and closes when an entry is neither an http(s) URL (IsRefURL) nor a
// whole match of key, the project's [tracker] key pattern ("" when it has no tracker, so only URLs
// pass), or when an entry is listed twice across both fields. Readying calls it.
func CheckRefs(f *Job, key string) error {
	var re *regexp.Regexp
	if key != "" {
		var err error
		if re, err = regexp.Compile("^(?:" + key + ")$"); err != nil {
			return fmt.Errorf("tracker key %q: %w", key, err)
		}
	}
	var errs []error
	seen := map[string]string{}
	for _, r := range f.TrackerRefs() {
		switch {
		case IsRefURL(r.Ref):
		case re == nil:
			errs = append(errs, fmt.Errorf("job %s's %s entry %q is not an http(s) URL, and the project has no [tracker] key to match it: use the issue's URL or set [tracker]",
				f.ID(), r.Field, r.Ref))
		case !re.MatchString(r.Ref):
			errs = append(errs, fmt.Errorf("job %s's %s entry %q is neither an http(s) URL nor a tracker key (%s)",
				f.ID(), r.Field, r.Ref, key))
		}
		if field, ok := seen[r.Ref]; ok {
			errs = append(errs, fmt.Errorf("job %s lists %q twice (in %s and %s): keep it once", f.ID(), r.Ref, field, r.Field))
			continue
		}
		seen[r.Ref] = r.Field
	}
	return errors.Join(errs...)
}
