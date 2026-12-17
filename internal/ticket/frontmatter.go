package ticket

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"

	"go.yaml.in/yaml/v3"
)

const delim = "---"

// HasFrontmatter reports whether data starts with a frontmatter delimiter line.
func HasFrontmatter(data []byte) bool { return bytes.HasPrefix(data, []byte(delim+"\n")) }

// splitFrontmatter splits data into the frontmatter (without delimiters) and the body.
func splitFrontmatter(data []byte) (fm, body []byte, err error) {
	if !HasFrontmatter(data) {
		return nil, nil, errors.New("missing frontmatter: file must start with a --- line")
	}
	rest := data[len(delim)+1:]
	for i := 0; ; {
		j := bytes.IndexByte(rest[i:], '\n')
		line := rest[i:]
		if j >= 0 {
			line = rest[i : i+j]
		}
		if string(line) == delim {
			if j < 0 {
				return rest[:i], nil, nil
			}
			return rest[:i], rest[i+j+1:], nil
		}
		if j < 0 {
			return nil, nil, errors.New("unterminated frontmatter: no closing --- line")
		}
		i += j + 1
	}
}

// Frontmatter is a file's YAML frontmatter as a node tree. Edits go through the setters, which keep
// the keys' order, styles and comments.
type Frontmatter struct {
	doc *yaml.Node
}

// ParseFrontmatter splits data into its frontmatter, which must be a YAML mapping, and the body.
func ParseFrontmatter(data []byte) (*Frontmatter, []byte, error) {
	fm, body, err := splitFrontmatter(data)
	if err != nil {
		return nil, nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return nil, nil, fmt.Errorf("frontmatter: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, errors.New("frontmatter: must be a YAML mapping")
	}
	return &Frontmatter{doc: &doc}, body, nil
}

// NewFrontmatter returns an empty frontmatter mapping.
func NewFrontmatter() *Frontmatter {
	return &Frontmatter{doc: &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
		{Kind: yaml.MappingNode, Tag: "!!map"},
	}}}
}

// Decode decodes the mapping into v.
func (f *Frontmatter) Decode(v any) error {
	if err := f.doc.Content[0].Decode(v); err != nil {
		return fmt.Errorf("frontmatter: %w", err)
	}
	return nil
}

// Render returns the file's bytes: the frontmatter between delimiter lines, then body.
func (f *Frontmatter) Render(body []byte) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(delim + "\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(f.doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	buf.WriteString(delim + "\n")
	buf.Write(body)
	return buf.Bytes(), nil
}

// SetString sets key to a string, double-quoted when the key is new.
func (f *Frontmatter) SetString(key, value string) {
	f.setScalar(key, "!!str", value, yaml.DoubleQuotedStyle)
}

// SetPlain sets key to a string written unquoted when the key is new, such as a status.
func (f *Frontmatter) SetPlain(key, value string) { f.setScalar(key, "!!str", value, 0) }

// SetInt sets key to an integer.
func (f *Frontmatter) SetInt(key string, n int) { f.setScalar(key, "!!int", strconv.Itoa(n), 0) }

// SetFloat sets key to a number, written without a trailing ".0" when it is whole.
func (f *Frontmatter) SetFloat(key string, v float64) {
	tag := "!!float"
	if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
		tag = "!!int"
	}
	f.setScalar(key, tag, strconv.FormatFloat(v, 'f', -1, 64), 0)
}

// Sub returns the mapping under key as a Frontmatter whose setters edit it in place, making key a
// block mapping first when it is missing or not a mapping.
func (f *Frontmatter) Sub(key string) *Frontmatter {
	n := f.valueNode(key)
	if n.Kind != yaml.MappingNode {
		*n = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map",
			HeadComment: n.HeadComment, LineComment: n.LineComment, FootComment: n.FootComment}
	}
	return &Frontmatter{doc: &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{n}}}
}

// SetBool sets key to a boolean.
func (f *Frontmatter) SetBool(key string, b bool) {
	f.setScalar(key, "!!bool", strconv.FormatBool(b), 0)
}

// SetStrings sets key to a flow sequence of double-quoted strings, keeping the value's comments.
func (f *Frontmatter) SetStrings(key string, values []string) {
	n := f.valueNode(key)
	seq := yaml.Node{
		Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle,
		HeadComment: n.HeadComment, LineComment: n.LineComment, FootComment: n.FootComment,
	}
	for _, v := range values {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v, Style: yaml.DoubleQuotedStyle})
	}
	*n = seq
}

// setScalar replaces key's value node, keeping its comments and (for an existing scalar) its style.
// newStyle applies when the key is new or its value wasn't a scalar.
func (f *Frontmatter) setScalar(key, tag, value string, newStyle yaml.Style) {
	n := f.valueNode(key)
	style := newStyle
	if n.Kind == yaml.ScalarNode {
		style = n.Style
	}
	*n = yaml.Node{
		Kind: yaml.ScalarNode, Tag: tag, Value: value, Style: style,
		HeadComment: n.HeadComment, LineComment: n.LineComment, FootComment: n.FootComment,
	}
}

// valueNode returns the value node for key, appending the key if it's missing.
func (f *Frontmatter) valueNode(key string) *yaml.Node {
	m := f.doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	v := &yaml.Node{}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// Delete removes key and its value, if present.
func (f *Frontmatter) Delete(key string) {
	m := f.doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}
