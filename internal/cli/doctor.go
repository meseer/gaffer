package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/macos"
	"github.com/meseer/gaffer/internal/plugins"
	"github.com/meseer/gaffer/internal/term"
)

func (a *App) runDoctor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Local repository checkout directory")
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS runner user")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if len(fs.Args()) > 1 {
		return fmt.Errorf("unexpected extra arguments: %s", strings.Join(fs.Args()[1:], " "))
	}

	client := gh.Client{Exec: a.Exec}
	mgr := a.newManager()
	st := term.ForWriter(a.Out)
	ok := true

	check := func(name string, err error, detail string) {
		if err != nil {
			ok = false
			fmt.Fprintf(a.Out, "%s %-24s %s\n", st.Red("✗"), name, st.Red(err.Error()))
		} else {
			fmt.Fprintf(a.Out, "%s %-24s %s\n", st.Green("✓"), name, detail)
		}
	}
	warn := func(name, detail string) {
		fmt.Fprintf(a.Out, "%s %-24s %s\n", st.Yellow("!"), name, st.Dim(detail))
	}

	// 1. gh CLI & auth
	if _, err := a.Exec.LookPath("gh"); err != nil {
		check("gh CLI", err, "")
	} else if err := client.AuthOK(ctx); err != nil {
		check("gh auth", err, "")
	} else {
		check("gh auth", nil, "authenticated")
	}

	// 2. Headless ci user
	if _, err := a.Exec.Output(ctx, "id", *ciUser); err != nil {
		check("runner user ("+*ciUser+")", err, "")
	} else {
		check("runner user ("+*ciUser+")", nil, "present")
	}

	// 3. Free disk space on /
	if dfOut, err := a.Exec.Output(ctx, "df", "-h", "/"); err == nil {
		lines := strings.Split(strings.TrimSpace(dfOut), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 4 {
				check("disk space (/)", nil, fields[3]+" available")
			}
		}
	}

	// 4. Managed LaunchDaemon runners
	if runners, err := mgr.List(ctx); err == nil {
		if len(runners) == 0 {
			warn("gaffer runners", "none registered yet (run `gaffer runner add <owner/repo>`)")
		} else {
			online := 0
			var bad []string
			for _, r := range runners {
				if r.DaemonUp && r.GitHub != nil && r.GitHub.Status == "online" {
					online++
				} else {
					state := "offline"
					if !r.DaemonUp {
						state = "daemon stopped"
					} else if r.GitHub == nil {
						state = "not found on GitHub"
					}
					bad = append(bad, fmt.Sprintf("%s (%s)", r.Label, state))
				}
			}
			if online < len(runners) {
				check("gaffer runners", fmt.Errorf("%d/%d online: %s", online, len(runners), strings.Join(bad, ", ")), "")
			} else {
				check("gaffer runners", nil, fmt.Sprintf("%d/%d online", online, len(runners)))
			}
		}
	}

	// 4b. Daily disk prune LaunchDaemon & TUI status plugins
	if exists, loaded := mgr.PruneScheduleStatus(ctx); exists && loaded {
		if current, err := mgr.PruneScriptCurrent(ctx, *ciUser, 14); err == nil && !current {
			warn("daily disk prune", "installed script is out of date (run `gaffer runner prune --install` to update)")
		} else {
			check("daily disk prune", nil, "scheduled (04:30 daily)")
		}
	} else if exists {
		warn("daily disk prune", "plist installed but daemon not loaded (run `gaffer runner prune --install`)")
	} else {
		warn("daily disk prune", "not installed (run `gaffer runner prune --install`)")
	}
	if rep, err := plugins.Status(plugins.Options{HomeDir: a.HomeDir, Exec: a.Exec}); err == nil {
		var missing []string
		var installed []string
		if rep.ClaudeInstalled {
			installed = append(installed, "claude")
		} else if rep.ClaudeDetected {
			missing = append(missing, "claude")
		}
		if rep.AgyInstalled {
			installed = append(installed, "agy")
		} else if rep.AgyHookInstalled && rep.AgyCustomStatusLine {
			warn("Antigravity statusLine", "custom statusLine present but disabled in ~/.gemini/antigravity-cli/settings.json")
		} else if rep.AgyDetected {
			missing = append(missing, "agy")
		}
		if len(missing) > 0 {
			warn("TUI status plugins", fmt.Sprintf("missing: %s (run `gaffer plugins install`)", strings.Join(missing, ", ")))
		} else if len(installed) > 0 {
			check("TUI status plugins", nil, strings.Join(installed, ", "))
		}
	}

	// 5. Local .github/gaffer.yml validation (if present)
	cfgPath := filepath.Join(*dir, ".github", "gaffer.yml")
	if raw, err := os.ReadFile(cfgPath); err == nil {
		if err := ValidateGafferYML(string(raw)); err != nil {
			check(".github/gaffer.yml", err, "")
		} else {
			check(".github/gaffer.yml", nil, "valid")
		}
	}

	// 6. Optional repository checks (explicit arg or git repo in --dir)
	repo, repoErr := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if repoErr == nil && repo != "" {
		fmt.Fprintf(a.Out, "\n%s\n", st.Bold("Repository: "+repo))
		isPrivate := false
		if info, err := client.Repo(ctx, repo); err != nil {
			check("repo access", err, "")
		} else {
			isPrivate = info.Private
			vis := "private"
			if !info.Private {
				vis = "public"
			}
			check("repo visibility", nil, vis)
		}

		var repoRunners []gh.RunnerInfo
		if runners, err := client.Runners(ctx, repo); err != nil {
			check("repo runners", err, "")
		} else if !isPrivate {
			if len(runners) > 0 {
				var names []string
				for _, r := range runners {
					names = append(names, r.Name)
				}
				check("repo runners", fmt.Errorf("self-hosted runners must not be attached to a public repository (%s)", strings.Join(names, ", ")), "")
			} else {
				check("runner mode", nil, "GitHub-hosted (public repo)")
			}
		} else if len(runners) == 0 {
			warn("repo runners", "none registered (run `gaffer runner add "+repo+"`)")
		} else {
			repoRunners = runners
			var parts, offline []string
			for _, r := range runners {
				parts = append(parts, fmt.Sprintf("%s=%s", r.Name, r.Status))
				if r.Status != "online" {
					offline = append(offline, r.Name)
				}
			}
			if len(offline) > 0 {
				check("repo runners", fmt.Errorf("offline: %s (%s)", strings.Join(offline, ", "), strings.Join(parts, ", ")), "")
			} else {
				check("repo runners", nil, strings.Join(parts, ", "))
			}
		}

		claudeOnMac := false
		if vars, err := client.Variables(ctx, repo); err == nil {
			claudeOnMac = isPrivate && claudeRunsSelfHosted(vars)
			if !isPrivate {
				if backend := strings.TrimSpace(vars["REVIEW_BACKEND"]); backend != "" {
					check("REVIEW_BACKEND var", nil, backend)
				} else {
					warn("REVIEW_BACKEND var", "unset (set REVIEW_BACKEND=claude or .github/gaffer.yml backends: [claude])")
				}
				if v, exists := vars["REVIEW_RUNNER"]; exists && claudeRunsSelfHosted(map[string]string{"REVIEW_RUNNER": v}) {
					warn("REVIEW_RUNNER var", "points to self-hosted on a public repo; remove it to use ubuntu-latest")
				}
			} else if v, exists := vars["REVIEW_RUNNER"]; exists {
				if err := checkReviewRunnerMatch("REVIEW_RUNNER", v, repoRunners); err != nil {
					check("REVIEW_RUNNER var", err, "")
				} else {
					check("REVIEW_RUNNER var", nil, v)
				}
			} else {
				warn("REVIEW_RUNNER var", "unset (Prepare/Verdict will run on ubuntu-latest)")
			}
		}

		if isPrivate && len(repoRunners) > 0 {
			var found, missing, unknown []string
			for _, l := range macos.ReviewerLogins {
				if l.Name == "claude" && !claudeOnMac {
					continue
				}
				present, known := mgr.LoginStatus(ctx, *ciUser, l)
				switch {
				case present:
					found = append(found, l.Name)
				case !known:
					unknown = append(unknown, l.Name)
				case !l.OptIn:
					missing = append(missing, "gaffer auth "+l.Name)
				}
			}
			name := "reviewer logins (" + *ciUser + ")"
			if len(found) > 0 {
				check(name, nil, strings.Join(found, ", "))
			}
			if len(missing) > 0 {
				warn(name, "missing; run: "+strings.Join(missing, ", "))
			}
			if len(unknown) > 0 {
				warn(name, "could not check without sudo: "+strings.Join(unknown, ", "))
			}
		}

		if secrets, err := client.SecretNames(ctx, repo); err == nil {
			hasDependabot := repoHasDependabot(ctx, client, *dir, repo)
			depSecrets, depErr := client.DependabotSecretNames(ctx, repo)
			if secrets[gafferAppIDSecretName] && secrets[gafferAppKeySecretName] {
				check("gaffer[bot] App", nil, "configured")
				if hasDependabot && depErr == nil {
					if depSecrets[gafferAppIDSecretName] && depSecrets[gafferAppKeySecretName] {
						check("  + dependabot secret", nil, "mirrored")
					} else {
						warn("  + dependabot secret", "not mirrored (Dependabot PRs will post as github-actions[bot]; run `gaffer auth app --dependabot "+repo+"`)")
					}
				}
			}
			if secrets[claudeOAuthSecretName] {
				check(claudeOAuthSecretName, nil, "configured")
				if hasDependabot && depErr == nil {
					if depSecrets[claudeOAuthSecretName] {
						check("  + dependabot secret", nil, "mirrored")
					} else {
						warn("  + dependabot secret", "not set (Dependabot PRs won't get Claude Actions reviews; run `gaffer auth claude --dependabot "+repo+"`)")
					}
				}
			} else if !claudeOnMac {
				warn(claudeOAuthSecretName, "not set; Claude reviews on GitHub-hosted runners cannot sign in (run `gaffer auth claude "+repo+"`)")
			}

			hasDepMerge := secrets[dependabotMergeSecretName] || (depErr == nil && depSecrets[dependabotMergeSecretName])
			if !hasDepMerge {
				if localRepo, rErr := client.DetectRepoFromGit(ctx, *dir); rErr == nil && strings.EqualFold(localRepo, repo) {
					if _, sErr := os.Stat(filepath.Join(*dir, ".github", "workflows", "dependabot-merge.yml")); sErr == nil {
						hasDepMerge = true
					}
				}
			}
			if hasDepMerge && depErr == nil {
				if secrets[dependabotMergeSecretName] && depSecrets[dependabotMergeSecretName] {
					check(dependabotMergeSecretName, nil, "configured (Actions + Dependabot)")
				} else if !secrets[dependabotMergeSecretName] && !depSecrets[dependabotMergeSecretName] && hasDependabotMergeApp(secrets) {
					check(dependabotMergeSecretName, nil, "using merge App (DEPENDABOT_APP_*)")
				} else {
					warn(dependabotMergeSecretName, "missing in Actions or Dependabot secrets (run `gaffer auth dependabot "+repo+"`)")
				}
			}

			if localRepo, rErr := client.DetectRepoFromGit(ctx, *dir); rErr == nil && strings.EqualFold(localRepo, repo) {
				if wantLabels := readLocalDependabotLabels(*dir); len(wantLabels) > 0 {
					if repoLabels, lErr := client.Labels(ctx, repo); lErr == nil {
						var missingLabels []string
						for _, lbl := range wantLabels {
							if !repoLabels[strings.ToLower(lbl)] {
								missingLabels = append(missingLabels, lbl)
							}
						}
						if len(missingLabels) > 0 {
							warn("dependabot labels", "missing on GitHub: "+strings.Join(missingLabels, ", ")+" (run `gaffer enable dependabot` to create)")
						} else {
							check("dependabot labels", nil, strings.Join(wantLabels, ", "))
						}
					}
				}
			}
		}
	}

	if !ok {
		return fmt.Errorf("doctor found one or more failing checks")
	}
	return nil
}

// claudeRunsSelfHosted mirrors the runs-on of the Claude jobs in review.yml for a private repo:
// CLAUDE_RUNNER, then REVIEW_RUNNER, then "ubuntu-latest".
func claudeRunsSelfHosted(vars map[string]string) bool {
	raw := strings.TrimSpace(vars["CLAUDE_RUNNER"])
	if raw == "" {
		raw = strings.TrimSpace(vars["REVIEW_RUNNER"])
	}
	return runsSelfHosted(raw)
}

func runsSelfHosted(raw string) bool {
	var labels []string
	if json.Unmarshal([]byte(raw), &labels) != nil {
		var single string
		_ = json.Unmarshal([]byte(raw), &single)
		labels = []string{single}
	}
	for _, l := range labels {
		if strings.EqualFold(l, "self-hosted") {
			return true
		}
	}
	return false
}

func checkReviewRunnerMatch(varName, raw string, runners []gh.RunnerInfo) error {
	var single string
	if err := json.Unmarshal([]byte(raw), &single); err == nil {
		// GitHub-hosted label like "ubuntu-latest" needs no self-hosted match.
		if single != "self-hosted" {
			return nil
		}
	}
	var wantLabels []string
	if err := json.Unmarshal([]byte(raw), &wantLabels); err != nil {
		return fmt.Errorf("invalid JSON in %s (%q): %w", varName, raw, err)
	}
	if len(wantLabels) == 0 {
		return fmt.Errorf("%s is empty", varName)
	}
	needsSelfHosted := false
	for _, l := range wantLabels {
		if strings.EqualFold(l, "self-hosted") {
			needsSelfHosted = true
			break
		}
	}
	if !needsSelfHosted {
		return nil
	}
	for _, r := range runners {
		if r.Status != "online" {
			continue
		}
		have := make(map[string]bool, len(r.Labels))
		for _, l := range r.Labels {
			have[strings.ToLower(l.Name)] = true
		}
		all := true
		for _, w := range wantLabels {
			if !have[strings.ToLower(w)] {
				all = false
				break
			}
		}
		if all {
			return nil
		}
	}
	return fmt.Errorf("no online runner matches %s=%s", varName, raw)
}

var (
	validSections        = map[string]bool{"review": true, "steward": true, "linear": true, "dependabot": true}
	validReviewKeys      = map[string]bool{"backends": true, "high_risk": true, "light": true, "avatar": true}
	validReviewAvatars   = map[string]bool{"off": true, "by-model": true, "random": true, "film-owl": true, "film-bot": true, "film-cat": true, "film-lantern": true, "soccer-bulldog": true, "soccer-owl": true, "soccer-bot": true, "soccer-fox": true}
	validStewardKeys     = map[string]bool{"tracker": true, "backend": true, "linear_team": true, "linear_project": true, "review_marker": true, "cloudflare_account": true, "cloudflare_api_script": true, "areas": true}
	validStewardTrackers = map[string]bool{"auto": true, "github": true, "linear": true}
	validStewardBackends = map[string]bool{"auto": true, "antigravity": true, "claude": true}
	validDependabotKeys  = map[string]bool{"zero_minor_auto_merge": true}
	validBooleans        = map[string]bool{"true": true, "false": true}
	validBackends        = map[string]bool{"antigravity": true, "claude": true, "codex": true}
	yamlKeyRe            = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*:\s*(.*)$`)
)

// ValidateGafferYML mirrors modules/review/config.py's strict validation rules.
func ValidateGafferYML(text string) error {
	section := ""
	currentListKey := ""
	for idx, raw := range strings.Split(text, "\n") {
		lineNo := idx + 1
		if strings.Contains(raw, "\t") {
			return fmt.Errorf("line %d: tabs are not supported; use spaces", lineNo)
		}
		cleaned := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" {
			continue
		}
		indent := len(cleaned) - len(strings.TrimLeft(cleaned, " "))
		if indent == 0 {
			currentListKey = ""
			if !strings.HasSuffix(trimmed, ":") {
				return fmt.Errorf("line %d: expected top-level section ending with ':'", lineNo)
			}
			sec := strings.TrimSpace(strings.TrimSuffix(trimmed, ":"))
			if !validSections[sec] {
				return fmt.Errorf("line %d: unknown section %q", lineNo, sec)
			}
			section = sec
			continue
		}
		if section == "" {
			return fmt.Errorf("line %d: indented line outside any section", lineNo)
		}
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			if currentListKey == "" {
				return fmt.Errorf("line %d: unexpected list item", lineNo)
			}
			item := unquoteYAML(strings.TrimSpace(trimmed[1:]))
			if section == "review" && currentListKey == "backends" && !validBackends[strings.ToLower(item)] {
				return fmt.Errorf("line %d: unknown backend %q", lineNo, item)
			}
			continue
		}
		m := yamlKeyRe.FindStringSubmatch(trimmed)
		if len(m) != 3 {
			return fmt.Errorf("line %d: unsupported YAML syntax %q", lineNo, trimmed)
		}
		key, val := m[1], strings.TrimSpace(m[2])
		if section == "review" && !validReviewKeys[key] {
			return fmt.Errorf("line %d: unknown key %q under review", lineNo, key)
		}
		if section == "steward" && !validStewardKeys[key] {
			return fmt.Errorf("line %d: unknown key %q under steward", lineNo, key)
		}
		if section == "dependabot" && !validDependabotKeys[key] {
			return fmt.Errorf("line %d: unknown key %q under dependabot", lineNo, key)
		}
		if strings.HasPrefix(val, "[") && !strings.HasSuffix(val, "]") {
			return fmt.Errorf("line %d: multiline inline lists are not supported; use block list syntax", lineNo)
		}
		if val == "" {
			if section == "review" && key == "avatar" {
				return fmt.Errorf("line %d: review.avatar must be a scalar string, not a list", lineNo)
			}
			if section == "dependabot" && key == "zero_minor_auto_merge" {
				return fmt.Errorf("line %d: dependabot.zero_minor_auto_merge must be a boolean (true or false), not a list", lineNo)
			}
			currentListKey = key
			continue
		}
		currentListKey = ""
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			if section == "review" && key == "avatar" {
				return fmt.Errorf("line %d: review.avatar must be a scalar string, not a list", lineNo)
			}
			if section == "steward" && key != "areas" {
				return fmt.Errorf("line %d: steward.%s must be a scalar string, not a list", lineNo, key)
			}
			if section == "dependabot" && key == "zero_minor_auto_merge" {
				return fmt.Errorf("line %d: dependabot.zero_minor_auto_merge must be a boolean (true or false), not a list", lineNo)
			}
			inner := strings.TrimSpace(val[1 : len(val)-1])
			if inner != "" {
				for _, part := range strings.Split(inner, ",") {
					item := unquoteYAML(part)
					if section == "review" && key == "backends" && !validBackends[strings.ToLower(item)] {
						return fmt.Errorf("line %d: unknown backend %q", lineNo, item)
					}
				}
			}
			continue
		}
		if section == "review" {
			if key == "avatar" {
				scalar := strings.ToLower(unquoteYAML(val))
				if !validReviewAvatars[scalar] {
					return fmt.Errorf("line %d: invalid review.avatar %q", lineNo, scalar)
				}
				continue
			}
			return fmt.Errorf("line %d: review.%s must be a list (got scalar %q)", lineNo, key, val)
		}
		if section == "steward" {
			if key == "areas" {
				return fmt.Errorf("line %d: steward.areas must be a list (got scalar %q)", lineNo, val)
			}
			scalar := strings.ToLower(unquoteYAML(val))
			if key == "tracker" && !validStewardTrackers[scalar] {
				return fmt.Errorf("line %d: invalid steward.tracker %q", lineNo, scalar)
			}
			if key == "backend" && !validStewardBackends[scalar] {
				return fmt.Errorf("line %d: invalid steward.backend %q", lineNo, scalar)
			}
		}
		if section == "dependabot" {
			scalar := strings.ToLower(unquoteYAML(val))
			if key == "zero_minor_auto_merge" && !validBooleans[scalar] {
				return fmt.Errorf("line %d: invalid dependabot.zero_minor_auto_merge %q (valid: true, false)", lineNo, scalar)
			}
		}
	}
	return nil
}

func stripYAMLComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || line[i-1] == ' ') {
				return line[:i]
			}
		}
	}
	return line
}

func unquoteYAML(val string) string {
	val = strings.TrimSpace(val)
	if len(val) >= 2 && ((val[0] == '\'' && val[len(val)-1] == '\'') || (val[0] == '"' && val[len(val)-1] == '"')) {
		return val[1 : len(val)-1]
	}
	return val
}
