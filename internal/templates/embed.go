package templates

import (
	"bytes"
	"embed"
	"fmt"
	"text/template"
)

//go:embed files/*.tmpl
var fs embed.FS

// WorkflowData configures rendered caller workflow templates.
type WorkflowData struct {
	Ref string // e.g. "v0" or "v0.1.0-rc1"
}

// DependabotWorkflowData configures the rendered dependabot-merge.yml caller workflow.
type DependabotWorkflowData struct {
	Ref           string // e.g. "v0"
	WorkflowsList string // inline YAML list, e.g. "[Review, CI, CodeQL]"
}

// LaunchDaemonData configures a macOS LaunchDaemon plist for a headless runner.
type LaunchDaemonData struct {
	Repo       string
	RunnerName string
	Label      string
	UserName   string
	HomeDir    string
	WorkingDir string
}

// PruneScriptData configures the daily multi-runner disk prune script.
type PruneScriptData struct {
	HomeDir  string
	DiagDays int
}

// PruneDaemonData configures the daily 04:30 LaunchDaemon plist for gaffer.prune.
type PruneDaemonData struct {
	Label      string
	ScriptPath string
	UserName   string
	HomeDir    string
}

func Render(name string, data any) (string, error) {
	raw, err := fs.ReadFile("files/" + name)
	if err != nil {
		return "", fmt.Errorf("read template %s: %w", name, err)
	}
	tmpl, err := template.New(name).Parse(string(raw))
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render template %s: %w", name, err)
	}
	return buf.String(), nil
}
