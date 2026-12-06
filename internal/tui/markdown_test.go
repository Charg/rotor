package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Charg/rotor/internal/ticket"
)

const mdFixture = `---
status: ready
secret: frontmatter-value
---
# Board UX

The board **explains** held work and renders *specs* with ` + "`code`" + `.

## Solution

1. Structured waits.
2. Held display, with a long line that has to wrap at the narrower of the two widths.

- one
- two

| Ticket | What                | Blocked by |
|--------|---------------------|------------|
| 01     | Structured waits    |            |
| 02     | Held display        | 01         |

> A quote.

` + "```go" + `
func main() {
	fmt.Println("hi")
}
` + "```" + `
`

// Rendered in the ansi theme, whose light and dark markdown styles differ.
func TestGoldenMarkdown(t *testing.T) {
	useTheme(t, themeANSI)
	for _, tc := range []struct {
		name  string
		width int
	}{{"markdown_wide", 100}, {"markdown_narrow", 50}} {
		t.Run(tc.name, func(t *testing.T) {
			var md markdown
			lines := md.render([]byte(mdFixture), tc.width, false)
			for i, l := range lines {
				if n := ansi.StringWidth(l); n > tc.width {
					t.Errorf("line %d is %d cells, want at most %d: %q", i, n, tc.width, ansi.Strip(l))
				}
			}
			out := strings.Join(lines, "\n")
			golden(t, tc.name, out)
			plain := ansi.Strip(out)
			if strings.Contains(plain, "frontmatter-value") || strings.Contains(plain, "status: ready") {
				t.Errorf("frontmatter rendered:\n%s", plain)
			}
			for _, w := range []string{"# Board UX", "## Solution", "Held display", "func main() {", "A quote."} {
				if !strings.Contains(plain, w) {
					t.Errorf("lacks %q:\n%s", w, plain)
				}
			}
			if !strings.Contains(out, "\x1b[") {
				t.Error("no styling")
			}
		})
	}
	var md markdown
	if dark, light := md.render([]byte(mdFixture), 80, false), md.render([]byte(mdFixture), 80, true); strings.Join(dark, "") == strings.Join(light, "") {
		t.Error("dark and light render the same")
	}
}

// The view renders a body once: re-rendering (the tick) hits the cache; a new width re-wraps.
func TestMarkdownCache(t *testing.T) {
	m, _ := mixed(t)
	f := m.files.Jobs[1]
	f.Body = []byte(mdFixture)
	send(t, m, tea.WindowSizeMsg{Width: 160, Height: 40})
	m.sel = ticket.JobID(1)
	send(t, m, key("enter"))
	_ = m.Render()
	n := m.md.renders
	if n == 0 {
		t.Fatal("nothing rendered")
	}
	send(t, m, tickMsg(now))
	_ = m.Render()
	_ = m.Render()
	if m.md.renders != n {
		t.Errorf("renders %d after re-rendering, want %d (cached)", m.md.renders, n)
	}
	send(t, m, tea.WindowSizeMsg{Width: 140, Height: 40})
	_ = m.Render()
	if m.md.renders == n {
		t.Error("width change didn't re-render")
	}
	if out := ansi.Strip(m.Render()); strings.Contains(out, "frontmatter-value") || !strings.Contains(out, "# Board UX") {
		t.Errorf("view:\n%s", out)
	}
}

func TestStripFrontmatter(t *testing.T) {
	for in, want := range map[string]string{
		"---\na: b\n---\n# T\n": "# T\n",
		"# T\n---\nx\n":         "# T\n---\nx\n",
		"---\nunterminated\n":   "---\nunterminated\n",
		"---\na: b\n---":        "",
	} {
		if got := string(stripFrontmatter([]byte(in))); got != want {
			t.Errorf("stripFrontmatter(%q) = %q, want %q", in, got, want)
		}
	}
}

// The light theme follows the terminal's background.
func TestMarkdownTheme(t *testing.T) {
	m := newModel(nil, Options{})
	if m.light {
		t.Fatal("light by default")
	}
	send(t, m, tea.BackgroundColorMsg{Color: whiteColor{}})
	if !m.light {
		t.Error("white background: want light")
	}
}

type whiteColor struct{}

func (whiteColor) RGBA() (r, g, b, a uint32) { return 0xffff, 0xffff, 0xffff, 0xffff }

// Under a hex theme glamour pads code lines inside the colour escape, so tabs expanded after
// rendering push lines past the width: no rendered line may be wider than asked for.
func TestMarkdownWidthHexThemes(t *testing.T) {
	for _, th := range []Theme{themeCatppuccin, themeDracula} {
		for _, light := range []bool{false, true} {
			for _, width := range []int{100, 50} {
				t.Run(fmt.Sprintf("%s/light=%v/%d", th.Name, light, width), func(t *testing.T) {
					useTheme(t, th)
					var md markdown
					for i, l := range md.render([]byte(mdFixture), width, light) {
						if n := ansi.StringWidth(l); n > width {
							t.Errorf("line %d is %d cells, want at most %d: %q", i, n, width, ansi.Strip(l))
						}
					}
				})
			}
		}
	}
}
