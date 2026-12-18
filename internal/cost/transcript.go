package cost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// transcriptLine is the part of a transcript line Transcript reads.
type transcriptLine struct {
	Type        string    `json:"type"`
	Timestamp   time.Time `json:"timestamp"`
	IsMeta      bool      `json:"isMeta"`
	IsSidechain bool      `json:"isSidechain"`
	Message     struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// block is one content block of a transcript message.
type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

// toolArgs are the input fields that name what a tool call acts on, in the order Transcript
// looks for one.
var toolArgs = []string{"command", "file_path", "path", "pattern", "url", "query", "skill", "description", "prompt"}

// toolLine is the most a tool call's line shows of its argument.
const toolLine = 120

// Transcript writes the Claude Code transcript at path for a person to read: a heading per turn
// (each prompt a person or rotor typed, with its time), the prompt quoted, then the agent's text
// and one line per tool call ("  → Bash  go test ./..."), a failed call's result flagged under it.
// Thinking, tool results that succeeded, meta lines and subagents' sidechains are left out; lines
// that aren't JSON are skipped.
func Transcript(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	bw := &errWriter{w: w}
	turn := 0
	for sc.Scan() {
		var l transcriptLine
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.IsMeta || l.IsSidechain {
			continue
		}
		var text string
		var blocks []block
		if json.Unmarshal(l.Message.Content, &text) != nil {
			_ = json.Unmarshal(l.Message.Content, &blocks)
		}
		switch l.Type {
		case "user":
			for _, b := range blocks {
				switch b.Type {
				case "text":
					text += b.Text
				case "tool_result":
					if b.IsError {
						bw.printf("  ✗ %s\n", clip(firstLine(resultText(b.Content))))
					}
				}
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			turn++
			if turn > 1 {
				bw.printf("\n")
			}
			bw.printf("── turn %d · %s\n", turn, l.Timestamp.Local().Format("2006-01-02 15:04:05"))
			for s := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
				bw.printf("> %s\n", s)
			}
		case "assistant":
			if text != "" {
				blocks = append(blocks, block{Type: "text", Text: text})
			}
			for _, b := range blocks {
				switch b.Type {
				case "text":
					if t := strings.TrimSpace(b.Text); t != "" {
						bw.printf("%s\n", t)
					}
				case "tool_use":
					bw.printf("  → %s  %s\n", b.Name, clip(firstLine(toolArg(b.Input))))
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return bw.err
}

// toolArg is what a tool call acts on: the first of toolArgs its input has, else its input.
func toolArg(in json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(in, &m) != nil {
		return string(in)
	}
	for _, k := range toolArgs {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	if len(m) == 0 {
		return ""
	}
	return string(in)
}

// resultText is a tool result's text: a string, or its text blocks joined.
func resultText(c json.RawMessage) string {
	var s string
	if json.Unmarshal(c, &s) == nil {
		return s
	}
	var bs []block
	_ = json.Unmarshal(c, &bs)
	var parts []string
	for _, b := range bs {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, " ")
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// clip cuts s to toolLine runes, marking the cut.
func clip(s string) string {
	if r := []rune(s); len(r) > toolLine {
		return string(r[:toolLine-1]) + "…"
	}
	return s
}

// errWriter keeps the first write error, so Transcript checks it once.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, a ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, a...)
	}
}
