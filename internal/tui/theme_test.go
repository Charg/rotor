package tui

import (
	"image/color"
	"strings"
	"testing"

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
	t.Cleanup(func() { applyTheme(themeANSI) })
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

// ansi keeps the board's colours from before themes: faint metadata, cyan headings, magenta
// cursor.
func TestANSIThemeIsTheDefault(t *testing.T) {
	if activeTheme.Name != DefaultTheme || DefaultTheme != "ansi" {
		t.Fatalf("active theme %q, want ansi", activeTheme.Name)
	}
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
