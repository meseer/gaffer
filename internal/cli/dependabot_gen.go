package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	workflowNameLineRe = regexp.MustCompile(`^name\s*:\s*(.+)$`)
	zeroMajorSemverRe = regexp.MustCompile(`^[~^<>=v\s]*0\.`)
	skipWalkDirs      = map[string]bool{
		".git": true, "node_modules": true, "vendor": true, "dist": true,
		"build": true, ".next": true, "target": true, ".venv": true,
		"venv": true, "__pycache__": true, ".cache": true, "tmp": true,
		".terraform": true, ".idea": true, ".vscode": true,
	}
	skipWorkflowFiles = map[string]bool{
		"dependabot-merge.yml":       true,
		"dependabot-merge.yaml":      true,
		"self-dependabot-merge.yml":  true,
		"self-dependabot-merge.yaml": true,
		"review-retry.yml":           true,
		"review-retry.yaml":          true,
		"steward.yml":                true,
		"steward.yaml":               true,
		"release-cli.yml":            true,
		"release-cli.yaml":           true,
	}
)

// DetectWorkflowNames scans .github/workflows/*.{yml,yaml} for PR/CI workflow names
// so dependabot-merge.yml triggers automatically after all checks finish.
func DetectWorkflowNames(dir string) []string {
	wfDir := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		return []string{"Review"}
	}
	var names []string
	seen := map[string]bool{"Review": true}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		base := e.Name()
		lower := strings.ToLower(base)
		if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
			continue
		}
		if skipWorkflowFiles[lower] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(wfDir, base))
		if err != nil {
			continue
		}
		text := string(raw)
		// Only include workflows whose `on:` trigger runs on PRs or pushes (skip workflow_call-only,
		// workflow_dispatch-only, and schedule-only workflows).
		if !workflowHasPRTrigger(text) {
			continue
		}
		for _, line := range strings.Split(text, "\n") {
			if m := workflowNameLineRe.FindStringSubmatch(strings.TrimRight(line, "\r")); len(m) == 2 {
				name := unquoteYAML(stripYAMLComment(m[1]))
				if name != "" && !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
				break
			}
		}
	}
	sort.Strings(names)
	return append([]string{"Review"}, names...)
}

type dependabotEntry struct {
	ecosystem       string
	directory       string
	directories     []string
	groupName       string
	excludePatterns []string
}

// GenerateDependabotYML scans dir for common package manifests and GitHub Actions
// workflows and generates a grouped, 5-day-cooldown .github/dependabot.yml.
func GenerateDependabotYML(dir string) (string, []string) {
	var entries []dependabotEntry
	var summary []string

	// 1. Always detect github-actions when .github/workflows exists (or will exist).
	actionDirs := []string{"/"}
	if hasCompositeActions(filepath.Join(dir, "actions")) {
		actionDirs = append(actionDirs, "/actions/*")
	}
	if hasCompositeActions(filepath.Join(dir, ".github", "actions")) {
		actionDirs = append(actionDirs, "/.github/actions/*")
	}
	entries = append(entries, dependabotEntry{
		ecosystem:   "github-actions",
		directories: actionDirs,
		groupName:   "actions",
	})
	summary = append(summary, "github-actions ("+strings.Join(actionDirs, ", ")+")")

	// 2. Scan repository tree (depth <= 4) for language ecosystems.
	var gomodDirs, npmDirs, gradleDirs, cargoDirs, pipDirs []string
	npmWorkspaces := map[string]bool{}
	npmZeroMajor := map[string][]string{}
	gradleRoots := map[string]bool{}
	cargoWorkspaces := map[string]bool{}

	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if rel != "." {
				if skipWalkDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				if strings.Count(rel, string(filepath.Separator)) >= 4 {
					return filepath.SkipDir
				}
			}
			return nil
		}
		parentRel := filepath.Dir(rel)
		webDir := "/"
		if parentRel != "." {
			webDir = "/" + filepath.ToSlash(parentRel)
		}
		switch d.Name() {
		case "go.mod":
			gomodDirs = append(gomodDirs, webDir)
		case "pnpm-workspace.yaml":
			npmWorkspaces[webDir] = true
		case "package.json":
			if raw, rErr := os.ReadFile(path); rErr == nil {
				var pkg map[string]any
				if json.Unmarshal(raw, &pkg) == nil {
					if _, hasWS := pkg["workspaces"]; hasWS {
						npmWorkspaces[webDir] = true
					}
					if z := extractZeroMajorNpmDeps(pkg); len(z) > 0 {
						npmZeroMajor[webDir] = append(npmZeroMajor[webDir], z...)
					}
				}
			}
			npmDirs = append(npmDirs, webDir)
		case "settings.gradle", "settings.gradle.kts":
			gradleRoots[webDir] = true
			gradleDirs = append(gradleDirs, webDir)
		case "build.gradle", "build.gradle.kts":
			gradleDirs = append(gradleDirs, webDir)
		case "Cargo.toml":
			if raw, rErr := os.ReadFile(path); rErr == nil && strings.Contains(string(raw), "[workspace]") {
				cargoWorkspaces[webDir] = true
			}
			cargoDirs = append(cargoDirs, webDir)
		case "pyproject.toml", "requirements.txt":
			pipDirs = append(pipDirs, webDir)
		}
		return nil
	})

	addDirs := func(ecosystem, prefix string, dirs []string, skipUnder map[string]bool, excludes map[string][]string) {
		dirs = dedupSorted(dirs)
		for _, d := range dirs {
			if isUnderAnyRoot(d, skipUnder) {
				continue
			}
			group := prefix
			if d != "/" {
				clean := strings.Trim(d, "/")
				clean = strings.ReplaceAll(clean, "/", "-")
				group = clean + "-" + prefix
			}
			var excl []string
			if excludes != nil {
				excl = append(excl, excludes[d]...)
				// For npm workspaces, also gather 0.x deps from workspace child package.json files.
				if skipUnder[d] {
					for subDir, pkgs := range excludes {
						if subDir != d && isUnderAnyRoot(subDir, map[string]bool{d: true}) {
							excl = append(excl, pkgs...)
						}
					}
				}
				excl = dedupSorted(excl)
			}
			entries = append(entries, dependabotEntry{
				ecosystem:       ecosystem,
				directory:       d,
				groupName:       group,
				excludePatterns: excl,
			})
			summary = append(summary, fmt.Sprintf("%s (%s)", ecosystem, d))
		}
	}

	addDirs("gomod", "go", gomodDirs, nil, nil)
	addDirs("npm", "npm", npmDirs, npmWorkspaces, npmZeroMajor)
	addDirs("gradle", "gradle", gradleDirs, gradleRoots, nil)
	addDirs("cargo", "cargo", cargoDirs, cargoWorkspaces, nil)
	addDirs("pip", "pip", pipDirs, nil, nil)

	var b strings.Builder
	b.WriteString("# Generated by gaffer: weekly grouped updates with a 5-day cooldown.\n")
	b.WriteString("# Security updates open immediately regardless of schedule or cooldown.\n")
	b.WriteString("version: 2\n\nupdates:\n")
	for i, e := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "  - package-ecosystem: %s\n", e.ecosystem)
		if len(e.directories) > 0 {
			b.WriteString("    directories:\n")
			for _, d := range e.directories {
				fmt.Fprintf(&b, "      - %s\n", d)
			}
		} else {
			fmt.Fprintf(&b, "    directory: %s\n", e.directory)
		}
		b.WriteString("    schedule:\n")
		b.WriteString("      interval: weekly\n")
		b.WriteString("      day: monday\n")
		b.WriteString("      time: '06:00'\n")
		b.WriteString("      timezone: America/Vancouver\n")
		b.WriteString("    cooldown:\n")
		b.WriteString("      default-days: 5\n")
		b.WriteString("    labels: [dependencies]\n")
		b.WriteString("    groups:\n")
		fmt.Fprintf(&b, "      %s:\n        update-types: [minor, patch]\n", e.groupName)
		if len(e.excludePatterns) > 0 {
			b.WriteString("        exclude-patterns:\n")
			for _, pat := range e.excludePatterns {
				fmt.Fprintf(&b, "          - %s\n", formatYAMLScalar(pat))
			}
		}
		fmt.Fprintf(&b, "      %s-security:\n        applies-to: security-updates\n        patterns: ['*']\n", e.groupName)
	}
	return b.String(), summary
}

func extractZeroMajorNpmDeps(pkg map[string]any) []string {
	var out []string
	for _, field := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
		deps, ok := pkg[field].(map[string]any)
		if !ok {
			continue
		}
		for name, rawVer := range deps {
			ver, ok := rawVer.(string)
			if !ok {
				continue
			}
			if zeroMajorSemverRe.MatchString(strings.TrimSpace(ver)) {
				out = append(out, name)
			}
		}
	}
	return dedupSorted(out)
}

func formatYAMLScalar(s string) string {
	if strings.ContainsAny(s, ":,[]{}#&*!|>'\"%@`") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "?") {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return s
}

func hasCompositeActions(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, f := range []string{"action.yml", "action.yaml"} {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), f)); err == nil {
				return true
			}
		}
	}
	return false
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	var out []string
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func isUnderAnyRoot(dir string, roots map[string]bool) bool {
	if len(roots) == 0 {
		return false
	}
	for r := range roots {
		if dir == r {
			continue
		}
		if r == "/" {
			return true
		}
		if strings.HasPrefix(dir, r+"/") {
			return true
		}
	}
	return false
}

// FormatYAMLStringList formats workflow names as an inline YAML array (e.g. [Review, CI, CodeQL]).
func FormatYAMLStringList(items []string) string {
	if len(items) == 0 {
		return "[Review]"
	}
	quoted := make([]string, len(items))
	for i, s := range items {
		if strings.ContainsAny(s, ":,[]{}#&*!|>'\"%@`") {
			quoted[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
		} else {
			quoted[i] = s
		}
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func workflowHasPRTrigger(text string) bool {
	isPREvent := func(ev string) bool {
		switch strings.ToLower(strings.TrimSpace(unquoteYAML(ev))) {
		case "pull_request", "pull_request_target", "push":
			return true
		}
		return false
	}
	inOn := false
	childIndent := -1
	for _, raw := range strings.Split(text, "\n") {
		cleaned := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			continue
		}
		indent := len(cleaned) - len(strings.TrimLeft(cleaned, " "))
		if indent == 0 {
			// F3: accept same-column list items (`- push`) directly under `on:`.
			if inOn && (strings.HasPrefix(trimmed, "- ") || trimmed == "-") {
				if childIndent < 0 {
					childIndent = 0
				}
				if childIndent == 0 && len(trimmed) > 2 && isPREvent(trimmed[2:]) {
					return true
				}
				continue
			}
			if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
				key := strings.ToLower(unquoteYAML(trimmed[:colon]))
				if key == "on" {
					rest := strings.TrimSpace(trimmed[colon+1:])
					if rest == "" {
						inOn = true
						childIndent = -1
						continue
					}
					if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
						for _, part := range strings.Split(rest[1:len(rest)-1], ",") {
							if isPREvent(part) {
								return true
							}
						}
						return false
					}
					return isPREvent(rest)
				}
			}
			if inOn {
				// Reached the next top-level key (e.g. permissions:, jobs:).
				return false
			}
			continue
		}
		if !inOn {
			continue
		}
		if childIndent < 0 {
			childIndent = indent
		}
		if indent != childIndent {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") {
			if isPREvent(trimmed[2:]) {
				return true
			}
			continue
		}
		if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
			if isPREvent(trimmed[:colon]) {
				return true
			}
		}
	}
	return false
}

// ExtractDependabotLabels parses all `labels:` entries (inline or block list) from .github/dependabot.yml.
func ExtractDependabotLabels(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		val := unquoteYAML(raw)
		if val == "" {
			return
		}
		key := strings.ToLower(val)
		if !seen[key] {
			seen[key] = true
			out = append(out, val)
		}
	}
	inLabels := false
	labelsIndent := 0
	for _, raw := range strings.Split(text, "\n") {
		cleaned := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			continue
		}
		indent := len(cleaned) - len(strings.TrimLeft(cleaned, " "))
		if inLabels {
			// F3: YAML allows sequence items at the same indentation as `labels:` (`indent >= labelsIndent`).
			if indent >= labelsIndent && strings.HasPrefix(trimmed, "- ") {
				add(strings.TrimSpace(trimmed[2:]))
				continue
			}
			inLabels = false
		}
		if strings.HasPrefix(trimmed, "labels:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "labels:"))
			if rest == "" {
				inLabels = true
				labelsIndent = indent
			} else if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
				inner := strings.TrimSpace(rest[1 : len(rest)-1])
				if inner != "" {
					for _, part := range strings.Split(inner, ",") {
						add(part)
					}
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// readLocalDependabotLabels reads labels referenced in .github/dependabot.yml or .yaml under dir.
func readLocalDependabotLabels(dir string) []string {
	for _, name := range []string{"dependabot.yml", "dependabot.yaml"} {
		if raw, err := os.ReadFile(filepath.Join(dir, ".github", name)); err == nil {
			return ExtractDependabotLabels(string(raw))
		}
	}
	return nil
}
