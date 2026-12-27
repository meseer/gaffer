package cli

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/meseer/gaffer/internal/term"
)

// replacedRefs says what still named a workflow that gaffer has just replaced.
type replacedRefs struct {
	Updated []string // files whose path to the old workflow now names the new one
	Check   []string // "file (what it mentions)": too ambiguous to change, so a person has to look
}

// updateReplacedRefs points the repository's own references at the workflow that replaced
// oldRel. Without it, a test or script that names the deleted file fails on the onboarding PR.
//
// Only "workflows/<file>" is rewritten, which covers paths, `uses:` and badge URLs. A bare file
// name can mean another file (.github/dependabot.yml), and a workflow's display name is prose,
// so those are only reported. Changelogs are history and stay as they are.
func (a *App) updateReplacedRefs(ctx context.Context, dir, oldRel, oldName, newRel string, dryRun bool) (replacedRefs, error) {
	var refs replacedRefs
	oldBase, newBase := path.Base(oldRel), path.Base(newRel)
	if oldBase == newBase {
		return refs, nil
	}
	args := []string{"-C", dir, "grep", "-I", "-l", "-z", "-F", "-e", oldBase}
	if oldName != "" {
		args = append(args, "-e", oldName)
	}
	args = append(args, "--", ".", ":(exclude)"+oldRel, ":(exclude)"+newRel)
	// git grep exits 1 when nothing matches, and fails outside a git checkout: nothing to update either way.
	listed, err := a.Exec.Output(ctx, "git", args...)
	if err != nil {
		return refs, nil
	}

	bareRe := regexp.MustCompile(`(^|[^A-Za-z0-9._-])` + regexp.QuoteMeta(oldBase) + `($|[^A-Za-z0-9_-])`)
	pathRe := regexp.MustCompile(`(^|[^A-Za-z0-9._-])workflows/` + regexp.QuoteMeta(oldBase) + `($|[^A-Za-z0-9_-])`)
	for _, rel := range strings.Split(listed, "\x00") {
		rel = strings.TrimSpace(rel)
		if rel == "" || strings.HasPrefix(strings.ToLower(path.Base(rel)), "changelog") {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(rel))
		// Never write through a symlink, which can lead out of the repository.
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return refs, fmt.Errorf("read %s: %w", rel, err)
		}
		// Twice, because two references that share one separator overlap.
		text := string(raw)
		for i := 0; i < 2; i++ {
			text = pathRe.ReplaceAllString(text, "${1}workflows/"+strings.ReplaceAll(newBase, "$", "$$")+"${2}")
		}
		if text != string(raw) {
			if !dryRun {
				if err := os.WriteFile(full, []byte(text), info.Mode().Perm()); err != nil {
					return refs, fmt.Errorf("update %s: %w", rel, err)
				}
			}
			refs.Updated = append(refs.Updated, rel)
		}
		if bareRe.MatchString(text) {
			refs.Check = append(refs.Check, fmt.Sprintf("`%s` (mentions `%s`)", rel, oldBase))
		} else if oldName != "" && strings.HasPrefix(rel, ".github/workflows/") && strings.Contains(text, oldName) {
			// A workflow_run trigger on a name that is gone never fires, and nothing says so.
			refs.Check = append(refs.Check, fmt.Sprintf("`%s` (mentions the workflow name `%s`)", rel, oldName))
		}
	}
	return refs, nil
}

// updateRefsToRemoved runs updateReplacedRefs for every removed workflow and prints what it did.
// names maps a removed path to the display name it had.
func (a *App) updateRefsToRemoved(ctx context.Context, dir string, removed []string, names map[string]string, dryRun bool) (replacedRefs, error) {
	var all replacedRefs
	if len(removed) == 0 {
		return all, nil
	}
	// The repository may already run gaffer's merge workflow under a file name of its own.
	newRel := DetectGafferWorkflows(dir)["dependabot-merge"]
	if newRel == "" {
		newRel = ".github/workflows/dependabot-merge.yml"
	}
	st := term.ForWriter(a.Out)
	seen := map[string]bool{}
	for _, oldRel := range removed {
		refs, err := a.updateReplacedRefs(ctx, dir, oldRel, names[oldRel], newRel, dryRun)
		if err != nil {
			return all, err
		}
		for _, rel := range refs.Updated {
			if seen[rel] {
				continue
			}
			seen[rel] = true
			all.Updated = append(all.Updated, rel)
			prefix := ""
			if dryRun {
				prefix = st.Dim("[dry-run]") + " "
			}
			fmt.Fprintf(a.Out, "%s%s %s %s\n", prefix, st.Green("update"), rel, st.Dim("(now names "+path.Base(newRel)+")"))
		}
		for _, line := range refs.Check {
			all.Check = append(all.Check, line)
			fmt.Fprintf(a.Out, "%s  %s\n", st.Yellow("check"), line)
		}
	}
	return all, nil
}

// removedWorkflowName reads a workflow's `name:` before the file is removed.
func removedWorkflowName(dir, rel string) string {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return extractWorkflowName(string(raw))
}
