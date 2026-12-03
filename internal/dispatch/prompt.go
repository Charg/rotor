package dispatch

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

// DefaultPrompt is the built-in worker prompt template. [worker].prompt in rotor.toml names a file,
// relative to the main checkout, that replaces it.
//
//go:embed worker-prompt.md
var DefaultPrompt string

// PromptData is what a worker prompt template can use.
type PromptData struct {
	ID         string // 00001/04
	Title      string
	TicketPath string // absolute, in the main checkout
	SpecPath   string // the feature's spec.md, or "" if it has none
	Branch     string
	Worktree   string
	Root       string // main checkout
	Result     string // where the worker writes its result ($ROTOR_RESULT)
	Verify     []string
	Project    string
}

// RenderPrompt renders the worker prompt: the template file at override (relative to root) when set,
// else DefaultPrompt.
func RenderPrompt(root, override string, data PromptData) (string, error) {
	text, name := DefaultPrompt, "worker-prompt.md"
	if override != "" {
		path := override
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("worker prompt: %w", err)
		}
		text, name = string(b), path
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("worker prompt: %w", err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("worker prompt: %w", err)
	}
	return strings.TrimSpace(b.String()), nil
}
