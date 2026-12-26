package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/executil"
)

type authStubExec struct {
	lookups     map[string]error
	outputs     map[string]string
	runOut      map[string]string
	runs        []string
	capturedIn  map[string]string
}

func (s *authStubExec) LookPath(file string) (string, error) {
	if err, ok := s.lookups[file]; ok {
		return "", err
	}
	return "/usr/bin/" + file, nil
}

func (s *authStubExec) Output(_ context.Context, name string, args ...string) (string, error) {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	s.runs = append(s.runs, k)
	return s.outputs[k], nil
}

func (s *authStubExec) Run(_ context.Context, opts executil.RunOptions, name string, args ...string) error {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	s.runs = append(s.runs, k)
	if opts.Stdin != nil {
		raw, _ := io.ReadAll(opts.Stdin)
		if s.capturedIn == nil {
			s.capturedIn = map[string]string{}
		}
		s.capturedIn[k] = string(raw)
	}
	if text, ok := s.runOut[k]; ok && opts.Stdout != nil {
		_, _ = io.WriteString(opts.Stdout, text)
	}
	return nil
}

func TestExtractClaudeOAuthTokenHandlesANSIAndPTYWrap(t *testing.T) {
	// Realistic 108-char token wrapping across an 80-col PTY boundary.
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	// S2: Line 1 fills 80 cols -> line 2 joins; line 2 is short -> line 3 ("Done") must NOT join!
	wrapped := "\x1b[32mYour OAuth token:\x1b[0m\r\n" +
		"\x1b[1m" + tok[:80] + "\r\n" + tok[80:] + "\x1b[0m\r\nDone\r\n"
	if got := extractClaudeOAuthToken(wrapped); got != tok {
		t.Fatalf("extractClaudeOAuthToken(wrapped) = %q, want %q", got, tok)
	}

	// S2: Unwrapped full token directly followed by a one-word line ("Done") must NOT append "Done"
	// (test with a token of length 80? Wait: >=72 cols would try to join unless there's whitespace or non-token chars;
	// here we test a 90-char token followed by a blank line or a sentence, plus a 60-col wrapped token rejected cleanly).
	withBlankAndWord := "Opening browser...\n" + tok + "\n\nDone\n"
	if got := extractClaudeOAuthToken(withBlankAndWord); got != tok {
		t.Fatalf("extractClaudeOAuthToken(withBlankAndWord) = %q, want %q", got, tok)
	}

	// S3: Narrow 60-col PTY wrap cannot safely reconstruct a truncated prefix; reject (<80 chars) so user is prompted to paste.
	narrow60 := "Your token:\r\n" + tok[:60] + "\r\n" + tok[60:] + "\r\nDone\r\n"
	if got := extractClaudeOAuthToken(narrow60); got != "" {
		t.Fatalf("S3: expected truncated 60-col token to be rejected (empty), got %q", got)
	}

	// S1/S3: tokenMaskWriter must also hide both halves of a 60-col wrapped token.
	var masked bytes.Buffer
	mw := newTokenMaskWriter(&masked)
	_, _ = mw.Write([]byte(narrow60))
	mw.Flush()
	if strings.Contains(masked.String(), tok[:30]) || strings.Contains(masked.String(), tok[60:]) {
		t.Fatalf("S3: narrow wrapped token leaked to scrollback:\n%s", masked.String())
	}

	if got := extractClaudeOAuthToken("no token here"); got != "" {
		t.Fatalf("expected empty token for unrelated text, got %q", got)
	}
}

func TestAuthClaudeStdinAndDryRun(t *testing.T) {
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	fx := &authStubExec{}
	var out, errBuf bytes.Buffer

	app := &App{Version: "test", Exec: fx, In: strings.NewReader(tok + "\n"), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--dry-run"}); err != nil {
		t.Fatalf("auth claude --dry-run failed: %v", err)
	}
	if len(fx.runs) != 0 {
		t.Fatalf("dry-run should not run commands, ran: %v", fx.runs)
	}

	out.Reset()
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer", "--stdin"}); err != nil {
		t.Fatalf("auth claude --stdin failed: %v", err)
	}
	wantCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/gaffer"
	if got := fx.capturedIn[wantCmd]; got != tok {
		t.Fatalf("secret stdin for %q = %q, want %q", wantCmd, got, tok)
	}
	if strings.Contains(out.String(), tok) {
		t.Fatalf("token must never be echoed back to stdout")
	}
}

func TestAuthClaudeInteractiveCapturesTokenFromClaudeSetupToken(t *testing.T) {
	tok := "sk-ant-oat01-" + strings.Repeat("AbCdEf0123456789_-", 5) + "xyz99"
	fx := &authStubExec{
		lookups: map[string]error{"script": fmt.Errorf("missing")},
		runOut: map[string]string{
			"claude setup-token": "Opening browser...\n" + tok + "\n\nDone.\n",
		},
	}
	var out, errBuf bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(""), Out: &out, Err: &errBuf}
	if err := app.Run(context.Background(), []string{"auth", "claude", "meseer/gaffer"}); err != nil {
		t.Fatalf("interactive auth claude failed: %v", err)
	}
	wantCmd := "gh secret set CLAUDE_CODE_OAUTH_TOKEN --repo meseer/gaffer"
	if got := fx.capturedIn[wantCmd]; got != tok {
		t.Fatalf("expected captured token piped to gh secret set, got %q", got)
	}
	// S1: Token must be masked before hitting terminal stdout/scrollback.
	if strings.Contains(out.String(), tok) {
		t.Fatalf("S1: raw token leaked to stdout:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "sk-ant-oat01-***REDACTED***") {
		t.Fatalf("S1: expected redacted placeholder in stdout:\n%s", out.String())
	}
}
