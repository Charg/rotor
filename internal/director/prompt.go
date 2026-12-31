package director

import (
	"bytes"
	"embed"
	"text/template"
)

//go:embed prompts/tick.md
var promptFS embed.FS

var tickTemplate = template.Must(template.ParseFS(promptFS, "prompts/tick.md"))

// TickPromptData is what a tick's first prompt (prompts/tick.md) is rendered from.
type TickPromptData struct {
	Goal string
	Tick int
	// Retry marks the one retry of a failed tick; Problem is why that one failed.
	Retry   bool
	Problem string
	// GoalPath, NotesPath and ResultPath are goal.md, notes.md and the tick's $ROTOR_RESULT.
	GoalPath   string
	NotesPath  string
	ResultPath string
	Triggers   []Trigger
	// Steering are the person's steering notes the tick must acknowledge.
	Steering []Note
}

// RenderTickPrompt renders a tick's first prompt.
func RenderTickPrompt(d TickPromptData) (string, error) {
	var b bytes.Buffer
	if err := tickTemplate.Execute(&b, d); err != nil {
		return "", err
	}
	return b.String(), nil
}
