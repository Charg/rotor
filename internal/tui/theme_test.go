package tui

import (
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Charg/rotor/internal/hc"
)

// slotTheme is a theme whose every slot is a different colour, so a style shows which slot it
// took.
func slotTheme() Theme {
	c := func(s string) color.Color { return lipgloss.Color(s) }
	return Theme{Name: "slots", Text: c("#000001"), Muted: c("#000002"), Surface: c("#000003"),
		Border: c("#000004"), Accent: c("#000005"), Info: c("#000006"), OK: c("#000007"),
		Warn: c("#000008"), Held: c("#000009"), Err: c("#00000a"), Base: c("#00000b")}
}

// useTheme applies t for the rest of the test, then puts the default back.
func useTheme(t *testing.T, th Theme) {
	t.Helper()
	applyTheme(th)
	t.Cleanup(func() { applyTheme(themes[DefaultTheme]) })
}

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

// Each phase takes its colour from the slot for its meaning.
func TestPhaseStylesUseSlots(t *testing.T) {
	th := slotTheme()
	useTheme(t, th)
	want := map[hc.Phase]color.Color{
		hc.PhaseBooting: th.Muted,
		hc.PhaseWorking: th.Info,
		hc.PhaseIdle:    th.OK,
		hc.PhaseBlocked: th.Warn,
		hc.PhaseError:   th.Err,
		hc.PhaseExited:  th.Err,
		hc.PhaseUnknown: th.Err,
	}
	for p, c := range want {
		if got := phaseStyles[p].GetForeground(); !sameColor(got, c) {
			t.Errorf("%s: foreground %v, want %v", p, got, c)
		}
	}
	if len(phaseStyles) != len(want) {
		t.Errorf("%d phase styles, want %d", len(phaseStyles), len(want))
	}
}

// The other board styles take their slots too, and a hex theme's bands write Base on the band.
func TestStylesUseSlots(t *testing.T) {
	th := slotTheme()
	useTheme(t, th)
	for name, tc := range map[string]struct {
		st   lipgloss.Style
		want color.Color
	}{
		"bold":       {stBold, th.Text},
		"dim":        {stDim, th.Muted},
		"column":     {stColHead, th.Accent},
		"job":        {stJob, th.Muted},
		"cursor":     {stCursor, th.Accent},
		"blocker":    {stBlocker, th.Warn},
		"held":       {stHeld, th.Held},
		"struck":     {stStruck, th.Muted},
		"border":     {stBorder, th.Border},
		"error":      {stErrText, th.Err},
		"pane title": {stPaneTitle, th.Accent},
		"warn band":  {stWarnBand, th.Base},
		"err band":   {stErrBand, th.Base},
	} {
		if got := tc.st.GetForeground(); !sameColor(got, tc.want) {
			t.Errorf("%s: foreground %v, want %v", name, got, tc.want)
		}
	}
	if !sameColor(stWarnBand.GetBackground(), th.Warn) || !sameColor(stErrBand.GetBackground(), th.Err) {
		t.Error("bands: want warn and err backgrounds")
	}
	if stDim.GetFaint() {
		t.Error("dim is faint with a Muted slot")
	}
}

// catppuccin is the default theme: the board starts in its dark flavour, Mocha.
func TestCatppuccinIsTheDefault(t *testing.T) {
	if DefaultTheme != "catppuccin" {
		t.Fatalf("default theme %q, want catppuccin", DefaultTheme)
	}
	if m := newModel(nil, Options{}); m.opts.Theme.Name != "catppuccin" || activeTheme.Name != "catppuccin-mocha" {
		t.Errorf("zero Theme: board theme %q, active %q; want catppuccin, Mocha", m.opts.Theme.Name, activeTheme.Name)
	}
}

// ansi keeps the board's colours from before themes: faint metadata, cyan headings, magenta
// cursor.
func TestANSITheme(t *testing.T) {
	useTheme(t, themeANSI)
	if _, none := stDim.GetForeground().(lipgloss.NoColor); !stDim.GetFaint() || !none {
		t.Error("dim: want faint with no colour")
	}
	for name, tc := range map[string]struct {
		st   lipgloss.Style
		want string
	}{
		"column": {stColHead, "6"}, "pane title": {stPaneTitle, "6"}, "cursor": {stCursor, "5"},
		"held": {stHeld, "214"}, "working": {phaseStyles[hc.PhaseWorking], "4"},
	} {
		if got := tc.st.GetForeground(); !sameColor(got, lipgloss.Color(tc.want)) {
			t.Errorf("%s: foreground %v, want %s", name, got, tc.want)
		}
	}
	md := mdStyle(themeANSI, false)
	if c := md.Heading.Color; c == nil || *c != "6" {
		t.Errorf("markdown heading colour %v, want 6", c)
	}
	if md.Code.Faint == nil || !*md.Code.Faint || md.Code.Color != nil {
		t.Error("markdown code: want faint with no colour")
	}
}

func TestGlamourColor(t *testing.T) {
	for in, want := range map[string]string{"6": "6", "214": "214", "#bd93f9": "#bd93f9"} {
		if got := glamourColor(lipgloss.Color(in)); got == nil || *got != want {
			t.Errorf("glamourColor(%s) = %v, want %s", in, got, want)
		}
	}
	if glamourColor(nil) != nil {
		t.Error("nil: want nil")
	}
}

func TestThemeNamed(t *testing.T) {
	if th, err := ThemeNamed("ansi"); err != nil || th.Name != "ansi" {
		t.Errorf("ansi: %v, %v", th.Name, err)
	}
	_, err := ThemeNamed("nope")
	if err == nil || !strings.Contains(err.Error(), "ansi") {
		t.Errorf("unknown: %v, want an error listing ansi", err)
	}
}

// Every theme the spec names can be looked up, and an unknown name lists them all.
func TestThemeRegistry(t *testing.T) {
	names := []string{"ansi", "dracula", "catppuccin", "catppuccin-latte", "catppuccin-frappe",
		"catppuccin-macchiato", "catppuccin-mocha"}
	for _, n := range names {
		if th, err := ThemeNamed(n); err != nil || th.Name != n {
			t.Errorf("%s: got %q, %v", n, th.Name, err)
		}
	}
	_, err := ThemeNamed("solarized")
	if err == nil {
		t.Fatal("solarized: want an error")
	}
	for _, n := range names {
		if !strings.Contains(err.Error(), n) {
			t.Errorf("error %q doesn't list %s", err, n)
		}
	}
}

// luminance is c's WCAG relative luminance.
func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		x := float64(v) / 0xffff
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// Every hex theme sets every slot, and its text and metadata read on its background.
func TestHexThemesContrast(t *testing.T) {
	bases := map[string]string{"dracula": "#282a36", "catppuccin-latte": "#eff1f5",
		"catppuccin-frappe": "#303446", "catppuccin-macchiato": "#24273a", "catppuccin-mocha": "#1e1e2e"}
	for name, base := range bases {
		t.Run(name, func(t *testing.T) {
			th, err := ThemeNamed(name)
			if err != nil {
				t.Fatal(err)
			}
			if !sameColor(th.Base, lipgloss.Color(base)) {
				t.Errorf("base %v, want %s", th.Base, base)
			}
			for slot, c := range map[string]color.Color{"text": th.Text, "muted": th.Muted,
				"surface": th.Surface, "border": th.Border, "accent": th.Accent, "info": th.Info,
				"ok": th.OK, "warn": th.Warn, "held": th.Held, "err": th.Err} {
				if c == nil {
					t.Errorf("%s unset", slot)
				}
			}
			bg := lipgloss.Color(base)
			if r := contrast(th.Text, bg); r < 4.5 {
				t.Errorf("text contrast %.2f, want >= 4.5", r)
			}
			if r := contrast(th.Muted, bg); r < 2.5 {
				t.Errorf("muted contrast %.2f, want >= 2.5", r)
			}
		})
	}
	// Only the hex themes and the automatic one are registered besides ansi.
	for _, n := range ThemeNames() {
		if _, ok := bases[n]; !ok && n != "ansi" && n != "catppuccin" {
			t.Errorf("theme %s has no contrast check", n)
		}
	}
}

// No theme paints a background on ordinary text: only the bands have one.
func TestThemesPaintNoBackground(t *testing.T) {
	for _, n := range ThemeNames() {
		th, _ := ThemeNamed(n)
		useTheme(t, th)
		styles := []lipgloss.Style{stBold, stDim, stColHead, stJob, stCursor, stBlocker, stHeld,
			stStruck, stErrText, stPaneTitle}
		for _, st := range phaseStyles {
			styles = append(styles, st)
		}
		for i, st := range styles {
			if _, none := st.GetBackground().(lipgloss.NoColor); !none {
				t.Errorf("%s: style %d has background %v", n, i, st.GetBackground())
			}
		}
	}
}

// catppuccin follows the terminal: Latte on a light background, Mocha on a dark one, re-applied
// when the background arrives.
func TestCatppuccinFollowsBackground(t *testing.T) {
	t.Cleanup(func() { applyTheme(themes[DefaultTheme]) })
	th, err := ThemeNamed("catppuccin")
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(nil, Options{Theme: th})
	latte, mocha := lipgloss.Color("#8839ef"), lipgloss.Color("#cba6f7")
	if !sameColor(stCursor.GetForeground(), mocha) {
		t.Errorf("before the background arrives: accent %v, want Mocha's mauve", stCursor.GetForeground())
	}
	send(t, m, tea.BackgroundColorMsg{Color: whiteColor{}})
	if !sameColor(stCursor.GetForeground(), latte) {
		t.Errorf("light background: accent %v, want Latte's mauve", stCursor.GetForeground())
	}
	send(t, m, tea.BackgroundColorMsg{Color: color.Black})
	if !sameColor(stCursor.GetForeground(), mocha) {
		t.Errorf("dark background: accent %v, want Mocha's mauve", stCursor.GetForeground())
	}
}

// $ROTOR_THEME wins over the user config file, which wins over the default; an unknown name fails.
func TestChooseTheme(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv(ThemeEnv, "")
	choose := func() string {
		t.Helper()
		th, err := ChooseTheme()
		if err != nil {
			t.Fatal(err)
		}
		return th.Name
	}
	if got := choose(); got != "catppuccin" {
		t.Errorf("no file, no env: %s, want catppuccin", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "rotor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rotor", "config.toml"), []byte("theme = \"dracula\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := choose(); got != "dracula" {
		t.Errorf("file: %s, want dracula", got)
	}
	t.Setenv(ThemeEnv, "catppuccin-mocha")
	if got := choose(); got != "catppuccin-mocha" {
		t.Errorf("env over file: %s, want catppuccin-mocha", got)
	}
	t.Setenv(ThemeEnv, "nope")
	if _, err := ChooseTheme(); err == nil || !strings.Contains(err.Error(), "dracula") {
		t.Errorf("unknown: %v, want an error listing the themes", err)
	}
}
