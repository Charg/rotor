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

// markdown renders specs, tickets and Q&A for the feature view with glamour, in the board's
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
}

type mdKey struct {
	sum   uint64
	width int
	light bool
}

// mdCacheMax bounds the cache; past it the cache starts over.
const mdCacheMax = 256

// render returns text as styled lines at most width cells wide, light or dark. Frontmatter is
// dropped. A render that fails shows the plain text.
func (md *markdown) render(text []byte, width int, light bool) []string {
	width = max(width, 10)
	h := fnv.New64a()
	_, _ = h.Write(text)
	key := mdKey{h.Sum64(), width, light}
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
	plain := wrapLines(strings.Split(strings.ReplaceAll(strings.TrimSpace(string(text)), "\t", "    "), "\n"), width)
	r, err := md.renderer(width, light)
	if err != nil {
		return plain
	}
	out, err := r.Render(string(text))
	if err != nil {
		return plain
	}
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		// Tabs (in code) have no fixed width on a terminal: expand them so lines fit.
		lines[i] = strings.TrimRight(strings.ReplaceAll(l, "\t", "    "), " ")
	}
	for len(lines) > 0 && ansi.Strip(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func (md *markdown) renderer(width int, light bool) (*glamour.TermRenderer, error) {
	k := mdRendererKey{width, light}
	if r, ok := md.renderers[k]; ok {
		return r, nil
	}
	r, err := glamour.NewTermRenderer(glamour.WithStyles(mdStyle(light)), glamour.WithWordWrap(width))
	if err != nil {
		return nil, err
	}
	if md.renderers == nil {
		md.renderers = map[mdRendererKey]*glamour.TermRenderer{}
	}
	md.renderers[k] = r
	return r, nil
}

// mdStyle is glamour's dark or light style in the board's palette: no margins, headings in the
// pane-title cyan, code dim.
func mdStyle(light bool) gansi.StyleConfig {
	s := styles.DarkStyleConfig
	if light {
		s = styles.LightStyleConfig
	}
	str := func(v string) *string { return &v }
	yes := func() *bool { b := true; return &b }
	var zero uint
	s.Document.Margin = &zero
	s.Document.BlockPrefix, s.Document.BlockSuffix = "", ""
	s.Document.Color = nil
	s.Heading.Color = str("6")
	s.H1 = gansi.StyleBlock{Prefix: "# ", Color: str("6"), Bold: yes()}
	s.H6.Color = str("6")
	s.Code = gansi.StyleBlock{Faint: yes()}
	s.CodeBlock.Chroma = nil
	s.CodeBlock.Faint = yes()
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
