package tui

import (
	"fmt"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/hc"
	"github.com/Charg/rotor/internal/review"
)

// Theme is the board's palette: colours by meaning, not by field. Every board style takes its
// colour from a slot (applyTheme); no colour is written anywhere else.
//
// A nil slot means "the terminal's own": no foreground for Text, faint for Muted. A theme never
// paints the whole screen: Surface is only for the selected card and callouts, and Base only
// says what background the theme was made for.
type Theme struct {
	Name string
	// Light is set on a theme made for a light background.
	Light bool

	Text    color.Color // titles
	Muted   color.Color // metadata, counts, ages
	Surface color.Color // selected card, callout background
	Border  color.Color // pane and card edges
	Accent  color.Color // selection, focus, headings
	Info    color.Color // working
	OK      color.Color // idle, done, passed
	Warn    color.Color // blocked, needs-input
	Held    color.Color // held, touches overlap
	Err     color.Color // failed, error, bounced

	// Base is the background the theme was made for. It is never painted: it is the text colour
	// on the warn and error bands, and what contrast is measured against.
	Base color.Color
	// Heading colours column headings, pane titles and markdown headings; nil uses Accent.
	Heading color.Color
	// OnWarn and OnErr are the text on the warn and error bands; nil uses Base.
	OnWarn, OnErr color.Color
}

// DefaultTheme is the theme used when none is chosen.
const DefaultTheme = "ansi"

// themeANSI is the terminal's own 16 colours, so the board follows the terminal's theme: the
// board as it was before themes.
var themeANSI = Theme{
	Name:    "ansi",
	Accent:  lipgloss.Color("5"),
	Heading: lipgloss.Color("6"),
	Info:    lipgloss.Color("4"),
	OK:      lipgloss.Color("2"),
	Warn:    lipgloss.Color("3"),
	Held:    lipgloss.Color("214"),
	Err:     lipgloss.Color("1"),
	OnWarn:  lipgloss.Color("0"),
	OnErr:   lipgloss.Color("15"),
}

// themes is the registry of named themes.
var themes = map[string]Theme{
	themeANSI.Name: themeANSI,
}

// ThemeNamed returns the registered theme called name. An unknown name is an error that lists
// the valid ones.
func ThemeNamed(name string) (Theme, error) {
	if t, ok := themes[name]; ok {
		return t, nil
	}
	return Theme{}, fmt.Errorf("unknown theme %q: want one of %s", name, strings.Join(ThemeNames(), ", "))
}

// ThemeNames lists the registered themes, sorted.
func ThemeNames() []string {
	return slices.Sorted(maps.Keys(themes))
}

// activeTheme is the theme the board's styles were last built from (applyTheme).
var activeTheme Theme

func init() { applyTheme(themeANSI) }

// fg colours st with c, or leaves the terminal's foreground when c is nil.
func fg(st lipgloss.Style, c color.Color) lipgloss.Style {
	if c == nil {
		return st
	}
	return st.Foreground(c)
}

// muted styles st as metadata: in Muted, or faint when the theme has none.
func (t Theme) muted(st lipgloss.Style) lipgloss.Style {
	if t.Muted == nil {
		return st.Faint(true)
	}
	return st.Foreground(t.Muted)
}

func (t Theme) heading() color.Color {
	if t.Heading != nil {
		return t.Heading
	}
	return t.Accent
}

func orBase(c, base color.Color) color.Color {
	if c != nil {
		return c
	}
	return base
}

// applyTheme builds every board style from t's slots.
func applyTheme(t Theme) {
	activeTheme = t
	base := lipgloss.NewStyle()
	bold := base.Bold(true)

	stBold = fg(bold, t.Text)
	stDim = t.muted(base)
	stColHead = fg(bold, t.heading())
	stJob = t.muted(base.Italic(true))
	stCursor = fg(bold, t.Accent)
	stBlocker = fg(base, t.Warn)
	stHeld = fg(base, t.Held)
	stStruck = t.muted(base.Strikethrough(true))
	stErrText = fg(base, t.Err)
	stWarnBand = fg(bold, orBase(t.OnWarn, t.Base)).Background(t.Warn)
	stErrBand = fg(bold, orBase(t.OnErr, t.Base)).Background(t.Err)
	stPaneTitle = fg(bold, t.heading())

	phaseStyles = map[hc.Phase]lipgloss.Style{
		hc.PhaseBooting: t.muted(base),
		hc.PhaseWorking: fg(base, t.Info),
		hc.PhaseIdle:    fg(base, t.OK),
		hc.PhaseBlocked: fg(bold, t.Warn),
		hc.PhaseError:   fg(bold, t.Err),
		hc.PhaseExited:  fg(base, t.Err),
		hc.PhaseUnknown: fg(base, t.Err),
	}
	toneStyles = map[review.Tone]lipgloss.Style{
		review.ToneGood:    phaseStyles[hc.PhaseIdle],
		review.ToneWorking: phaseStyles[hc.PhaseWorking],
		review.ToneWaiting: stHeld,
		review.ToneBad:     stErrText,
	}
}

// glamourColor is c as glamour writes a colour: an ANSI index or #rrggbb; nil for no colour.
func glamourColor(c color.Color) *string {
	var s string
	switch c := c.(type) {
	case nil:
		return nil
	case ansi.BasicColor:
		s = strconv.Itoa(int(c))
	case ansi.IndexedColor:
		s = strconv.Itoa(int(c))
	default:
		r, g, b, _ := c.RGBA()
		s = fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
	}
	return &s
}
