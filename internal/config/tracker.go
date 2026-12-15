package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Tracker is the whole-project [tracker] section: how a job's refs and closes entries that are
// keys look and open. rotor only carries the references (job.CheckRefs, job.RefURL); it never
// calls a tracker. Zero means no tracker: only full URLs are accepted.
type Tracker struct {
	// Key is a regular expression a bare key (LIN-123) must match whole.
	Key string `toml:"key"`
	// URL opens a key: {key} (job.KeyPlaceholder) is replaced by it.
	URL string `toml:"url"`
}

// validate checks the [tracker] section: both key and url or neither, key compiling, url holding
// {key}.
func (t Tracker) validate() []error {
	if t.Key == "" && t.URL == "" {
		return nil
	}
	var errs []error
	if t.Key == "" || t.URL == "" {
		errs = append(errs, errors.New("tracker: set both key and url, or neither"))
	}
	if t.Key != "" {
		if _, err := regexp.Compile(t.Key); err != nil {
			errs = append(errs, fmt.Errorf("tracker.key %q: %w", t.Key, err))
		}
	}
	if t.URL != "" && !strings.Contains(t.URL, "{key}") {
		errs = append(errs, fmt.Errorf("tracker.url %q: must contain {key}", t.URL))
	}
	return errs
}
