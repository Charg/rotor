package config

import (
	"fmt"
	"time"
)

// Debounce defaults of a goal director's ticks ([director] quiet and gap).
const (
	DefaultDirectorQuiet = 2 * time.Minute
	DefaultDirectorGap   = 5 * time.Minute
)

// Director is the whole-project [director] section: how a goal director's ticks are paced.
// Triggers coalesce for Quiet after the latest one, and a tick starts at least Gap after the last
// one ended. Stop triggers (internal/director) are never delayed.
type Director struct {
	Quiet time.Duration `toml:"quiet"`
	Gap   time.Duration `toml:"gap"`
}

func (d Director) validate() []error {
	var errs []error
	if d.Quiet <= 0 {
		errs = append(errs, fmt.Errorf("director.quiet %s: must be positive", d.Quiet))
	}
	if d.Gap <= 0 {
		errs = append(errs, fmt.Errorf("director.gap %s: must be positive", d.Gap))
	}
	return errs
}
