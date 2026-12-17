package config

import (
	"errors"
	"fmt"
	"strings"
)

// Slots is the whole-project [slots] section: the range of numbered slots rotor hands its
// worktrees (internal/slot), one each, so a project's setup can keep services apart (a port
// block, a database, a Compose project). Zero means no slots: nothing is allocated and no
// ROTOR_SLOT is set.
type Slots struct {
	// Min and Max bound the range, inclusive: 1 <= Min <= Max.
	Min int `toml:"min"`
	Max int `toml:"max"`
	// Busy is an optional shell command, run through sh -c with ROTOR_SLOT set, that exits 0 when
	// the slot is in use on this machine (a stack someone else left running). A slot it can't
	// check counts as busy.
	Busy string `toml:"busy"`
}

// Enabled reports whether the project hands out slots.
func (s Slots) Enabled() bool { return s != Slots{} }

// Count is how many slots the range holds (0 when disabled).
func (s Slots) Count() int {
	if !s.Enabled() || s.Min > s.Max {
		return 0
	}
	return s.Max - s.Min + 1
}

// String is the range as "min..max".
func (s Slots) String() string { return fmt.Sprintf("%d..%d", s.Min, s.Max) }

// validate checks the [slots] section: none, or 1 <= min <= max and busy one command.
func (s Slots) validate() []error {
	if !s.Enabled() {
		return nil
	}
	var errs []error
	switch {
	case s.Min < 1:
		errs = append(errs, fmt.Errorf("slots.min %d: must be at least 1", s.Min))
	case s.Max < s.Min:
		errs = append(errs, fmt.Errorf("slots.max %d: must be at least slots.min (%d)", s.Max, s.Min))
	}
	if s.Busy != "" && strings.TrimSpace(s.Busy) == "" {
		errs = append(errs, errors.New("slots.busy: must be a command, or unset"))
	}
	return errs
}
