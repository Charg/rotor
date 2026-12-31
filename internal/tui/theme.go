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

	"github.com/Charg/rotor/internal/board"
	"github.com/Charg/rotor/internal/hc"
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

	// lightTheme and darkTheme make an automatic theme: For picks one by the terminal's
	// background.
	lightTheme, darkTheme *Theme
}

// Auto reports whether t picks a theme by the terminal's background (For).
func (t Theme) Auto() bool { return t.lightTheme != nil }

// For is the theme to apply on a light or dark terminal background: an automatic theme's light
// or dark one, else t itself.
func (t Theme) For(light bool) Theme {
	switch {
	case !t.Auto():
		return t
	case light:
		return *t.lightTheme
	default:
		return *t.darkTheme
	}
}

// DefaultTheme is the theme used when none is chosen.
const DefaultTheme = "catppuccin"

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

// hexTheme is a theme from hex colours, in slot order: text, muted, surface, border, accent,
// info, ok, warn, held, err; base is its background.
func hexTheme(name string, light bool, base string, slots [10]string) Theme {
	c := func(i int) color.Color { return lipgloss.Color(slots[i]) }
	return Theme{Name: name, Light: light, Base: lipgloss.Color(base),
		Text: c(0), Muted: c(1), Surface: c(2), Border: c(3), Accent: c(4),
		Info: c(5), OK: c(6), Warn: c(7), Held: c(8), Err: c(9)}
}

var (
	themeDracula = hexTheme("dracula", false, "#282a36", [10]string{
		"#f8f8f2", "#6272a4", "#44475a", "#44475a", "#bd93f9",
		"#8be9fd", "#50fa7b", "#f1fa8c", "#ffb86c", "#ff5555"})

	// Catppuccin's flavours map text, overlay0, surface0, surface1, mauve, blue, green, yellow,
	// peach and red; Latte's muted is overlay1, since overlay0 is too faint on its base.
	themeLatte = withOnWarn(hexTheme("catppuccin-latte", true, "#eff1f5", [10]string{
		"#4c4f69", "#8c8fa1", "#ccd0da", "#bcc0cc", "#8839ef",
		"#1e66f5", "#40a02b", "#df8e1d", "#fe640b", "#d20f39"}))
	themeFrappe = hexTheme("catppuccin-frappe", false, "#303446", [10]string{
		"#c6d0f5", "#737994", "#414559", "#51576d", "#ca9ee6",
		"#8caaee", "#a6d189", "#e5c890", "#ef9f76", "#e78284"})
	themeMacchiato = hexTheme("catppuccin-macchiato", false, "#24273a", [10]string{
		"#cad3f5", "#6e738d", "#363a4f", "#494d64", "#c6a0f6",
		"#8aadf4", "#a6da95", "#eed49f", "#f5a97f", "#ed8796"})
	themeMocha = hexTheme("catppuccin-mocha", false, "#1e1e2e", [10]string{
		"#cdd6f4", "#6c7086", "#313244", "#45475a", "#cba6f7",
		"#89b4fa", "#a6e3a1", "#f9e2af", "#fab387", "#f38ba8"})

	// themeCatppuccin is Latte on a light terminal background and Mocha on a dark one.
	themeCatppuccin = Theme{Name: "catppuccin", lightTheme: &themeLatte, darkTheme: &themeMocha}
)

// withOnWarn writes the warn band in t's Text: a light theme's base is too pale on its yellow.
func withOnWarn(t Theme) Theme {
	t.OnWarn = t.Text
	return t
}

// themes is the registry of named themes.
var themes = map[string]Theme{}

func init() {
	for _, t := range []Theme{themeANSI, themeDracula, themeCatppuccin, themeLatte, themeFrappe, themeMacchiato, themeMocha} {
		themes[t.Name] = t
	}
	applyTheme(themes[DefaultTheme])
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

// applyTheme builds every board style from t's slots. An automatic theme applies its dark one;
// the board re-applies by the terminal's background (Model.setTheme).
func applyTheme(t Theme) {
	t = t.For(false)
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
	stOK = fg(base, t.OK)
	stWarnBand = fg(bold, orBase(t.OnWarn, t.Base)).Background(t.Warn)
	stErrBand = fg(bold, orBase(t.OnErr, t.Base)).Background(t.Err)
	stPaneTitle = fg(bold, t.heading())
	stText = fg(base, t.Text)
	stInfo = fg(base, t.Info)
	stWarn = fg(base, t.Warn)
	stRailWarn = fg(base, t.Warn)
	stRailInfo = fg(base, t.Info)
	stRailMuted = t.muted(base)
	stBorder = fg(base, t.Border)
	if t.Border == nil {
		stBorder = t.muted(base)
	}
	// A theme without a Surface (ansi) still shows the selected card as a block: on the
	// terminal's bright black, which every palette has.
	stSurface = base.Background(lipgloss.Color("8"))
	if t.Surface != nil {
		stSurface = base.Background(t.Surface)
	}
	// Pills (the header's "rotor", the attention list's headings): the theme's base on its
	// accent, or reversed when it has no accent.
	stPill = fg(bold, t.Base).Background(t.Accent)
	if t.Accent == nil {
		stPill = bold.Reverse(true)
	}
	stKey = fg(bold, t.Accent)
	// Selected text (select.go): the theme's base on its accent, or reversed when it has no
	// base or accent (ansi).
	stSelect = base.Reverse(true)
	if t.Accent != nil && t.Base != nil {
		stSelect = base.Foreground(t.Base).Background(t.Accent)
	}

	phaseStyles = map[hc.Phase]lipgloss.Style{
		hc.PhaseBooting: t.muted(base),
		hc.PhaseWorking: fg(base, t.Info),
		hc.PhaseIdle:    fg(base, t.OK),
		hc.PhaseBlocked: fg(bold, t.Warn),
		hc.PhaseError:   fg(bold, t.Err),
		hc.PhaseExited:  fg(base, t.Err),
		hc.PhaseUnknown: fg(base, t.Err),
	}
	toneStyles = map[board.Tone]lipgloss.Style{
		board.ToneGood:    phaseStyles[hc.PhaseIdle],
		board.ToneWorking: phaseStyles[hc.PhaseWorking],
		board.ToneWaiting: stHeld,
		board.ToneWarn:    stWarn,
		board.ToneBad:     stErrText,
		board.ToneMuted:   stDim,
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
