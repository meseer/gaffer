package cli

import (
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/term"
)

const claudeOAuthSecretName = "CLAUDE_CODE_OAUTH_TOKEN"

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
	case "help", "--help", "-h":
		a.printAuthUsage()
		return nil
	default:
		a.printAuthUsage()
		return fmt.Errorf("unknown auth provider %q (available: claude)", args[0])
	}
}

func (a *App) printAuthUsage() {
	fmt.Fprint(a.Out, `Configure provider credentials for GitHub-hosted gaffer workflows.

Usage:
  gaffer auth claude [flags] [owner/repo]   Run 'claude setup-token' and store CLAUDE_CODE_OAUTH_TOKEN
`)
}

func (a *App) runAuthClaude(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("auth claude", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to detect owner/repo")
	fromStdin := fs.Bool("stdin", false, "Read CLAUDE_CODE_OAUTH_TOKEN directly from stdin without launching a browser")
	dryRun := fs.Bool("dry-run", false, "Show planned actions without running claude or setting secrets")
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
		if *fromStdin {
			fmt.Fprintf(a.Out, "%s Would read %s from stdin and run: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, claudeOAuthSecretName, repo)
		} else {
			fmt.Fprintf(a.Out, "%s Would launch 'claude setup-token' (opens browser approval) and pipe the token to: gh secret set %s --repo %s\n", tag, claudeOAuthSecretName, repo)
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
			line, _ := bufio.NewReader(a.In).ReadString('\n')
			token = extractClaudeOAuthToken(line)
			if token == "" {
				return fmt.Errorf("cancelled: no valid Claude OAuth token (sk-ant-oat01-...) provided")
			}
		}
	}

	client := gh.Client{Exec: a.Exec}
	fmt.Fprintf(a.Out, "\n%s Storing %s on %s...\n", st.Cyan("->"), claudeOAuthSecretName, repo)
	if err := client.SetSecret(ctx, repo, claudeOAuthSecretName, token); err != nil {
		return fmt.Errorf("set %s on %s: %w", claudeOAuthSecretName, repo, err)
	}
	fmt.Fprintf(a.Out, "%s Configured %s on %s\n", st.Green("✓"), claudeOAuthSecretName, repo)
	return nil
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
