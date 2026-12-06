package tui

import (
	"bytes"
	"hash/fnv"
	"strings"

	"charm.land/glamour/v2"
	gansi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

// markdown renders specs, tickets and Q&A for the job view with glamour, in the board's
// palette, and caches what it rendered: the board re-renders every tick, and a body only changes
// when its file does.
type markdown struct {
	renderers map[mdRendererKey]*glamour.TermRenderer
	cache     map[mdKey][]string
	// renders counts actual renders (cache misses), for tests.
	renders int
}

type mdRendererKey struct {
	width int
	light bool
	theme string
}

type mdKey struct {
	sum   uint64
	width int
	light bool
	theme string
}

// mdCacheMax bounds the cache; past it the cache starts over.
const mdCacheMax = 256

// render returns text as styled lines at most width cells wide, light or dark, in the active
// theme. A theme made for one background (with a Base) uses glamour's style for that background.
// Frontmatter is dropped. A render that fails shows the plain text.
func (md *markdown) render(text []byte, width int, light bool) []string {
	width = max(width, 10)
	if activeTheme.Base != nil {
		light = activeTheme.Light
	}
	h := fnv.New64a()
	_, _ = h.Write(text)
	key := mdKey{h.Sum64(), width, light, activeTheme.Name}
	if lines, ok := md.cache[key]; ok {
		return lines
	}
	md.renders++
	lines := md.renderUncached(stripFrontmatter(text), width, light)
	if md.cache == nil || len(md.cache) >= mdCacheMax {
		md.cache = map[mdKey][]string{}
	}
	md.cache[key] = lines
	return lines
}

func (md *markdown) renderUncached(text []byte, width int, light bool) []string {
	// Tabs (in code) have no fixed width on a terminal: expand them before glamour lays the text
	// out, so it pads and wraps lines to the width they really take.
	src := strings.ReplaceAll(string(text), "\t", "    ")
	plain := wrapLines(strings.Split(strings.TrimSpace(src), "\n"), width)
	r, err := md.renderer(width, light)
	if err != nil {
		return plain
	}
	out, err := r.Render(src)
	if err != nil {
		return plain
	}
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		// Guard: never hand the pane a line wider than it asked for.
		lines[i] = ansi.Truncate(strings.TrimRight(l, " "), width, "")
	}
	for len(lines) > 0 && ansi.Strip(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func (md *markdown) renderer(width int, light bool) (*glamour.TermRenderer, error) {
	k := mdRendererKey{width, light, activeTheme.Name}
	if r, ok := md.renderers[k]; ok {
		return r, nil
	}
	r, err := glamour.NewTermRenderer(glamour.WithStyles(mdStyle(activeTheme, light)), glamour.WithWordWrap(width))
	if err != nil {
		return nil, err
	}
	if md.renderers == nil {
		md.renderers = map[mdRendererKey]*glamour.TermRenderer{}
	}
	md.renderers[k] = r
	return r, nil
}

// mdStyle is glamour's dark or light style in t's palette: no margins, text in Text, headings in
// the pane-title colour, code muted.
func mdStyle(t Theme, light bool) gansi.StyleConfig {
	s := styles.DarkStyleConfig
	if light {
		s = styles.LightStyleConfig
	}
	yes := func() *bool { b := true; return &b }
	var zero uint
	s.Document.Margin = &zero
	s.Document.BlockPrefix, s.Document.BlockSuffix = "", ""
	s.Document.Color = glamourColor(t.Text)
	heading := glamourColor(t.heading())
	s.Heading.Color = heading
	s.H1 = gansi.StyleBlock{Prefix: "# ", Color: heading, Bold: yes()}
	s.H6.Color = heading
	code := gansi.StylePrimitive{Color: glamourColor(t.Muted)}
	if t.Muted == nil {
		code.Faint = yes()
	}
	s.Code = gansi.StyleBlock{StylePrimitive: code}
	s.CodeBlock.Chroma = nil
	s.CodeBlock.Faint = code.Faint
	if code.Color != nil {
		s.CodeBlock.Color = code.Color
	}
	s.CodeBlock.Margin = &zero
	return s
}

// stripFrontmatter drops a leading YAML frontmatter block (between --- lines).
func stripFrontmatter(text []byte) []byte {
	rest, ok := bytes.CutPrefix(text, []byte("---\n"))
	if !ok {
		rest, ok = bytes.CutPrefix(text, []byte("---\r\n"))
	}
	if !ok {
		return text
	}
	for i := 0; i < len(rest); {
		end := bytes.IndexByte(rest[i:], '\n')
		line := rest[i:]
		if end >= 0 {
			line = rest[i : i+end]
		}
		if string(bytes.TrimRight(line, "\r")) == "---" {
			if end < 0 {
				return nil
			}
			return rest[i+end+1:]
		}
		if end < 0 {
			break
		}
		i += end + 1
	}
	return text
}
