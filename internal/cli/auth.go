package cli

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/term"
)

const (
	claudeOAuthSecretName      = "CLAUDE_CODE_OAUTH_TOKEN"
	dependabotMergeSecretName  = "DEPENDABOT_MERGE_TOKEN"
	dependabotAppIDSecretName  = "DEPENDABOT_APP_ID"
	dependabotAppKeySecretName = "DEPENDABOT_APP_PRIVATE_KEY"
)

func hasDependabotMergeApp(secrets map[string]bool) bool {
	return secrets[dependabotAppIDSecretName] && secrets[dependabotAppKeySecretName]
}

// minClaudeOAuthTokenLen guards against storing a truncated token (real Anthropic
// `sk-ant-oat01-...` tokens are ~108 characters; anything shorter than 80 chars was cut off).
const minClaudeOAuthTokenLen = 80

var (
	ansiCSIRe        = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRe        = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	claudeOAuthTokRe = regexp.MustCompile(`sk-ant-oat01-[A-Za-z0-9_-]{20,}`)
	tokenContRe      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

func (a *App) runAuth(ctx context.Context, args []string) error {
	if len(args) == 0 {
		a.printAuthUsage()
		return nil
	}
	switch args[0] {
	case "claude":
		return a.runAuthClaude(ctx, args[1:])
	case "dependabot":
		return a.runAuthDependabot(ctx, args[1:])
	case "help", "--help", "-h":
		a.printAuthUsage()
		return nil
	default:
		a.printAuthUsage()
		return fmt.Errorf("unknown auth provider %q (available: claude, dependabot)", args[0])
	}
}

func (a *App) printAuthUsage() {
	fmt.Fprint(a.Out, `Configure provider credentials for GitHub-hosted gaffer workflows.

Usage:
  gaffer auth claude [flags] [owner/repo]       Run 'claude setup-token' and store CLAUDE_CODE_OAUTH_TOKEN
                                                (auto-mirrors to Dependabot secrets when dependabot.yml exists)
  gaffer auth dependabot [flags] [owner/repo]   Store DEPENDABOT_MERGE_TOKEN in both Actions and Dependabot secrets
`)
}

// repoHasDependabot checks whether .github/dependabot.yml (or .yaml) exists in the
// repository, checking local dir first when its git origin matches repo, else GitHub API.
func repoHasDependabot(ctx context.Context, client gh.Client, dir, repo string) bool {
	if dir != "" {
		if localRepo, err := client.DetectRepoFromGit(ctx, dir); err == nil && strings.EqualFold(localRepo, repo) {
			for _, name := range []string{"dependabot.yml", "dependabot.yaml"} {
				if _, err := os.Stat(filepath.Join(dir, ".github", name)); err == nil {
					return true
				}
			}
			// Also check remote default branch in case local checkout is on an older branch.
		}
	}
	return client.RepoHasFile(ctx, repo, ".github/dependabot.yml") ||
		client.RepoHasFile(ctx, repo, ".github/dependabot.yaml")
}

func (a *App) runAuthClaude(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth claude", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	fromStdin := fs.Bool("stdin", false, "Read CLAUDE_CODE_OAUTH_TOKEN directly from stdin without launching a browser")
	forceDependabot := fs.Bool("dependabot", false, "Also mirror token to Dependabot secrets (auto-enabled when .github/dependabot.yml exists)")
	noDependabot := fs.Bool("no-dependabot", false, "Do not mirror token to Dependabot secrets (Actions secrets only)")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without running claude or setting secrets")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if *forceDependabot && *noDependabot {
		return fmt.Errorf("cannot pass both --dependabot and --no-dependabot")
	}
	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}

	client := gh.Client{Exec: a.Exec}
	mirrorDependabot := *forceDependabot
	if !*forceDependabot && !*noDependabot {
		mirrorDependabot = repoHasDependabot(ctx, client, *dir, repo)
	}

	st := term.ForWriter(a.Out)
	if *dryRun {
		tag := st.Dim("[dry-run]")
		if *fromStdin {
			fmt.Fprintf(a.Out, "%s Would read %s from stdin and run: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, claudeOAuthSecretName, repo)
		} else {
			fmt.Fprintf(a.Out, "%s Would launch 'claude setup-token' (opens browser approval) and pipe the token to: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, repo)
		}
		if mirrorDependabot {
			fmt.Fprintf(a.Out, "%s Would also mirror to Dependabot secrets: gh secret set %s --app dependabot --repo %s\n", tag, claudeOAuthSecretName, repo)
		}
		return nil
	}

	var token string
	if *fromStdin {
		raw, err := io.ReadAll(a.In)
		if err != nil {
			return fmt.Errorf("read token from stdin: %w", err)
		}
		token = extractClaudeOAuthToken(string(raw))
		if token == "" {
			return fmt.Errorf("no valid Claude OAuth token (sk-ant-oat01-...) found on stdin")
		}
	} else {
		if _, err := a.Exec.LookPath("claude"); err != nil {
			return fmt.Errorf("'claude' CLI not found on PATH; install Claude Code first or pass a token via --stdin")
		}
		fmt.Fprintf(a.Out, "%s Opening Claude Code OAuth setup in your browser (%s)...\n", st.Cyan("->"), st.Bold("claude setup-token"))
		fmt.Fprintf(a.Out, "   %s\n\n", st.Dim("Approve in the browser; gaffer will pipe the token straight to gh secret set "+claudeOAuthSecretName+" --repo "+repo))

		var captured bytes.Buffer
		maskedOut := newTokenMaskWriter(a.Out)
		tee := io.MultiWriter(maskedOut, &captured)
		runOpts := executil.RunOptions{
			Stdin:  a.In,
			Stdout: tee,
			Stderr: tee,
		}
		var runErr error
		if _, err := a.Exec.LookPath("script"); err == nil {
			if runtime.GOOS == "darwin" {
				runErr = a.Exec.Run(ctx, runOpts, "script", "-q", "/dev/null", "claude", "setup-token")
			} else {
				runErr = a.Exec.Run(ctx, runOpts, "script", "-q", "-c", "claude setup-token", "/dev/null")
			}
		} else {
			runErr = a.Exec.Run(ctx, runOpts, "claude", "setup-token")
		}
		maskedOut.Flush()
		if runErr != nil {
			return fmt.Errorf("claude setup-token failed: %w", runErr)
		}

		token = extractClaudeOAuthToken(captured.String())
		if token == "" {
			fmt.Fprintf(a.Out, "\n%s Could not detect the token automatically from claude setup-token output.\n", st.Yellow("!"))
			fmt.Fprintf(a.Out, "Paste the sk-ant-oat01-... token (or press Enter to cancel): ")
			line, readErr := readSecretLine(ctx, a.In, a.Out)
			if readErr != nil {
				return readErr
			}
			token = extractClaudeOAuthToken(line)
			if token == "" {
				return fmt.Errorf("cancelled: no valid Claude OAuth token (sk-ant-oat01-...) provided")
			}
		}
	}

	fmt.Fprintf(a.Out, "\n%s Storing %s on %s...\n", st.Cyan("->"), claudeOAuthSecretName, repo)
	if err := client.SetSecret(ctx, repo, claudeOAuthSecretName, token); err != nil {
		return fmt.Errorf("set %s on %s: %w", claudeOAuthSecretName, repo, err)
	}
	if mirrorDependabot {
		fmt.Fprintf(a.Out, "%s Mirroring %s to Dependabot secrets on %s...\n", st.Cyan("->"), claudeOAuthSecretName, repo)
		if err := client.SetDependabotSecret(ctx, repo, claudeOAuthSecretName, token); err != nil {
			return fmt.Errorf("stored %s in Actions secrets, but mirroring to Dependabot secrets failed (pass --no-dependabot to skip): %w", claudeOAuthSecretName, err)
		}
		fmt.Fprintf(a.Out, "%s Configured %s on %s (Actions + Dependabot)\n", st.Green("✓"), claudeOAuthSecretName, repo)
		return nil
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s\n", st.Green("✓"), claudeOAuthSecretName, repo)
	return nil
}

func (a *App) runAuthDependabot(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth dependabot", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	fromStdin := fs.Bool("stdin", false, "Read DEPENDABOT_MERGE_TOKEN directly from stdin")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without setting secrets")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	repo, err := a.resolveRepoFromDir(ctx, *dir, fs.Args())
	if err != nil {
		return err
	}

	st := term.ForWriter(a.Out)
	if *dryRun {
		tag := st.Dim("[dry-run]")
		fmt.Fprintf(a.Out, "%s Would store %s in both Actions and Dependabot secrets on %s:\n", tag, dependabotMergeSecretName, repo)
		fmt.Fprintf(a.Out, "  gh secret set %s --repo %s\n", dependabotMergeSecretName, repo)
		fmt.Fprintf(a.Out, "  gh secret set %s --app dependabot --repo %s\n", dependabotMergeSecretName, repo)
		return nil
	}

	var token string
	if *fromStdin {
		raw, err := io.ReadAll(a.In)
		if err != nil {
			return fmt.Errorf("read token from stdin: %w", err)
		}
		token = strings.TrimSpace(string(raw))
	} else {
		fmt.Fprintf(a.Out, "%s Create a fine-grained PAT scoped ONLY to %s:\n", st.Cyan("->"), st.Bold(repo))
		fmt.Fprintf(a.Out, "   https://github.com/settings/personal-access-tokens/new\n")
		fmt.Fprintf(a.Out, "   %s\n", st.Dim("Repository permissions: Contents (Read & write), Pull requests (Read & write), Workflows (Read & write)"))
		fmt.Fprintf(a.Out, "\nPaste the PAT (or press Enter to cancel): ")
		var readErr error
		token, readErr = readSecretLine(ctx, a.In, a.Out)
		if readErr != nil {
			return readErr
		}
	}
	if len(token) < 20 || strings.ContainsAny(token, " \t\r\n") {
		return fmt.Errorf("invalid or empty token for %s (expected a single-line GitHub fine-grained PAT)", dependabotMergeSecretName)
	}

	client := gh.Client{Exec: a.Exec}
	fmt.Fprintf(a.Out, "%s Storing %s in Actions secrets on %s...\n", st.Cyan("->"), dependabotMergeSecretName, repo)
	if err := client.SetSecret(ctx, repo, dependabotMergeSecretName, token); err != nil {
		return fmt.Errorf("set %s (Actions) on %s: %w", dependabotMergeSecretName, repo, err)
	}
	fmt.Fprintf(a.Out, "%s Storing %s in Dependabot secrets on %s...\n", st.Cyan("->"), dependabotMergeSecretName, repo)
	if err := client.SetDependabotSecret(ctx, repo, dependabotMergeSecretName, token); err != nil {
		return fmt.Errorf("stored %s in Actions secrets, but Dependabot secret failed: %w", dependabotMergeSecretName, err)
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s (Actions + Dependabot)\n", st.Green("✓"), dependabotMergeSecretName, repo)
	return nil
}

func readSecretLine(ctx context.Context, in io.Reader, out io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			cmd := exec.Command("stty", "-echo")
			cmd.Stdin = f
			if cmd.Run() == nil {
				defer func() {
					restore := exec.Command("stty", "echo")
					restore.Stdin = f
					_ = restore.Run()
					if out != nil {
						fmt.Fprintln(out)
					}
				}()
			}
		}
	}
	ch := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		ch <- strings.TrimSpace(line)
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case val := <-ch:
		return val, nil
	}
}

// minPTYWrapWidth is the minimum visible width of a line containing a Claude OAuth token
// before the next line is treated as a terminal-width continuation rather than separate output.
const minPTYWrapWidth = 72

// extractClaudeOAuthToken finds a `sk-ant-oat01-...` token in plain or PTY-wrapped ANSI output.
func extractClaudeOAuthToken(raw string) string {
	clean := ansiOSCRe.ReplaceAllString(raw, "")
	clean = ansiCSIRe.ReplaceAllString(clean, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "")

	lines := strings.Split(clean, "\n")
	for i := 0; i < len(lines); i++ {
		rawLine := lines[i]
		trimmed := strings.TrimSpace(rawLine)
		idx := strings.Index(trimmed, "sk-ant-oat01-")
		if idx < 0 {
			continue
		}
		candidate := trimmed[idx:]
		// S2: Only join a continuation line when the preceding line actually filled
		// the terminal column width (real PTY wrap), so a short word like "Done" on
		// the following line is never appended to the token.
		prevLen := len(strings.TrimRight(rawLine, " \t"))
		for j := i + 1; j < len(lines) && prevLen >= minPTYWrapWidth; j++ {
			nextRaw := lines[j]
			next := strings.TrimSpace(nextRaw)
			if next == "" || !tokenContRe.MatchString(next) {
				break
			}
			candidate += next
			prevLen = len(strings.TrimRight(nextRaw, " \t"))
		}
		if m := claudeOAuthTokRe.FindString(candidate); len(m) >= minClaudeOAuthTokenLen {
			return m
		}
	}
	if m := claudeOAuthTokRe.FindString(clean); len(m) >= minClaudeOAuthTokenLen {
		return m
	}
	return ""
}

// tokenMaskWriter buffers only lines that may contain a Claude OAuth token so interactive
// prompts flush immediately while `sk-ant-oat01-...` values (including PTY-wrapped continuations)
// are redacted before reaching terminal scrollback (S1).
type tokenMaskWriter struct {
	dst          io.Writer
	buf          bytes.Buffer
	redactNextLn bool
}

func newTokenMaskWriter(dst io.Writer) *tokenMaskWriter {
	return &tokenMaskWriter{dst: dst}
}

func (w *tokenMaskWriter) Write(p []byte) (int, error) {
	if _, err := w.buf.Write(p); err != nil {
		return 0, err
	}
	for {
		data := w.buf.Bytes()
		nl := bytes.IndexByte(data, '\n')
		if nl < 0 {
			// Flush partial non-token lines immediately so interactive prompts stay responsive.
			s := string(data)
			if !w.redactNextLn && !strings.Contains(s, "sk-ant-") && !mayBeTokenPrefix(s) {
				_, _ = w.dst.Write(data)
				w.buf.Reset()
			}
			break
		}
		line := string(data[:nl+1])
		w.buf.Next(nl + 1)
		w.emitLine(line)
	}
	return len(p), nil
}

func (w *tokenMaskWriter) Flush() {
	if w.buf.Len() > 0 {
		w.emitLine(w.buf.String())
		w.buf.Reset()
	}
}

func (w *tokenMaskWriter) emitLine(line string) {
	plain := ansiCSIRe.ReplaceAllString(ansiOSCRe.ReplaceAllString(line, ""), "")
	trimmed := strings.TrimSpace(strings.TrimRight(plain, "\r\n"))
	if w.redactNextLn {
		if trimmed != "" && tokenContRe.MatchString(trimmed) {
			w.redactNextLn = len(strings.TrimRight(plain, "\r\n \t")) >= minPTYWrapWidth
			return
		}
		w.redactNextLn = false
	}
	if strings.Contains(line, "sk-ant-oat01-") {
		redacted := claudeOAuthTokRe.ReplaceAllString(line, "sk-ant-oat01-***REDACTED***")
		tokLen := 0
		if m := claudeOAuthTokRe.FindString(plain); m != "" {
			tokLen = len(m)
		}
		if redacted == line {
			// Short fragment before PTY wrap.
			idx := strings.Index(line, "sk-ant-oat01-")
			redacted = line[:idx] + "sk-ant-oat01-***REDACTED***\n"
		}
		// Keep masking the next line if the token filled the line OR looks wrapped mid-token (<80 chars).
		w.redactNextLn = len(strings.TrimRight(plain, "\r\n \t")) >= minPTYWrapWidth || tokLen < minClaudeOAuthTokenLen
		_, _ = io.WriteString(w.dst, redacted)
		return
	}
	_, _ = io.WriteString(w.dst, line)
}

func mayBeTokenPrefix(s string) bool {
	const prefix = "sk-ant-oat01-"
	for i := 1; i < len(prefix) && i <= len(s); i++ {
		if strings.HasSuffix(s, prefix[:i]) {
			return true
		}
	}
	return false
}
