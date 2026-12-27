package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/meseer/gaffer/internal/macos"
)

var testClaudeToken = "sk-ant-oat01-" + strings.Repeat("a", 95)

const (
	asCI           = "sudo -u ci env HOME=/Users/ci PATH=/Users/ci/.local/bin:/opt/homebrew/bin:/Users/ci/.local/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin SSH_CONNECTION=1 "
	storeClaudeCmd = `sudo -u ci sh -c mkdir -p "$(dirname "$1")" && umask 077 && cat > "$1.tmp" && mv -f "$1.tmp" "$1" _ /Users/ci/.config/gaffer/claude-oauth-token`
)

func runnerLoginFile(name string) string {
	l, _ := macos.FindReviewerLogin(name)
	return "/Users/ci/" + l.File
}

func runAuth(fx *authStubExec, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	app := &App{Version: "test", Exec: fx, In: strings.NewReader(stdin), Out: &out, Err: &out}
	err := app.Run(context.Background(), append([]string{"auth"}, args...))
	return out.String(), err
}

func TestAuthRunnerLogins(t *testing.T) {
	// Same command shape for all three; agy and codex run their own login as ci.
	for name, cmds := range map[string][2]string{
		"agy":   {"agy login", "agy login --status"},
		"codex": {"codex login --device-auth", "codex login status"},
	} {
		login, status := cmds[0], cmds[1]
		fx := &authStubExec{}
		out, err := runAuth(fx, "", name)
		if err != nil || !strings.Contains(strings.Join(fx.runs, "\n"), asCI+login) {
			t.Errorf("%s: expected %q as ci, err=%v runs=%v", name, login, err, fx.runs)
		}
		if !strings.Contains(out, "login ready") {
			t.Errorf("%s: expected success:\n%s", name, out)
		}
		// The CLI has the last word: exiting 0 without being signed in is a failure.
		fx = &authStubExec{errs: map[string]error{asCI + status: errors.New("exit status 1")}}
		if out, err := runAuth(fx, "", name); err == nil || !strings.Contains(err.Error(), "not signed in") || strings.Contains(out, "login ready") {
			t.Errorf("%s: expected not-signed-in error, got %v\n%s", name, err, out)
		}
	}

	// Claude's token goes to a file through stdin, never via argv, output, or a repo secret.
	fx := &authStubExec{}
	out, err := runAuth(fx, testClaudeToken+"\n", "claude", "--stdin")
	if err != nil || fx.capturedIn[storeClaudeCmd] != testClaudeToken+"\n" {
		t.Fatalf("expected token stored for ci, err=%v captured=%v", err, fx.capturedIn)
	}
	if strings.Contains(out+strings.Join(fx.runs, "\n"), testClaudeToken) || strings.Contains(strings.Join(fx.runs, "\n"), "gh ") {
		t.Errorf("token leaked or GitHub touched: %v\n%s", fx.runs, out)
	}

	// A token that did not reach the file is reported as a failure.
	fx = &authStubExec{errs: map[string]error{"sudo -u ci test -s " + runnerLoginFile("claude"): errors.New("exit status 1")}}
	if _, err := runAuth(fx, testClaudeToken+"\n", "claude", "--stdin"); err == nil || !strings.Contains(err.Error(), "was not saved") {
		t.Errorf("expected missing-file error, got %v", err)
	}

	// Missing CLI stops before asking for a token.
	fx = &authStubExec{errs: map[string]error{asCI + "sh -c command -v claude": errors.New("exit status 1")}}
	if _, err := runAuth(fx, "", "claude"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("expected CLI error, got %v", err)
	}

	// Dry run executes nothing; agy/codex reject a repository.
	fx = &authStubExec{}
	if _, err := runAuth(fx, "", "codex", "--dry-run"); err != nil || len(fx.runs) != 0 {
		t.Errorf("dry run ran %v (err=%v)", fx.runs, err)
	}
	if _, err := runAuth(&authStubExec{}, "", "agy", "meseer/demo"); err == nil {
		t.Error("expected agy to reject a repository argument")
	}
}

func TestLoginStatusDistinguishesMissingFromUnknown(t *testing.T) {
	l, _ := macos.FindReviewerLogin("agy")
	fail := errors.New("exit status 1")
	file := runnerLoginFile("agy")
	alt := "/Users/ci/" + l.AltFile
	sudoCmd := `sudo -n -u ci sh -c for f; do test -s "$f" && echo yes && exit; done; echo no _ ` + file + " " + alt
	unreadable := map[string]error{"test -s " + file: fail, "test -s " + alt: fail, "test -x /Users/ci/.gemini/antigravity-cli": fail}
	for name, tc := range map[string]struct {
		fx             *authStubExec
		present, known bool
	}{
		"present":         {&authStubExec{}, true, true},
		"only newer file": {&authStubExec{errs: map[string]error{"test -s " + file: fail}}, true, true},
		"missing":         {&authStubExec{errs: map[string]error{"test -s " + file: fail, "test -s " + alt: fail}}, false, true},
		"no directory": {&authStubExec{errs: map[string]error{"test -s " + file: fail, "test -s " + alt: fail,
			"test -e /Users/ci/.gemini/antigravity-cli": fail, "test -e /Users/ci/.gemini": fail}}, false, true},
		"sudo says yes":  {&authStubExec{errs: unreadable, runOut: map[string]string{sudoCmd: "yes\n"}}, true, true},
		"sudo says no":   {&authStubExec{errs: unreadable, runOut: map[string]string{sudoCmd: "no\n"}}, false, true},
		"sudo not ready": {&authStubExec{errs: unreadable}, false, false},
	} {
		present, known := macos.NewManager(tc.fx).LoginStatus(context.Background(), "ci", l)
		if present != tc.present || known != tc.known {
			t.Errorf("%s: got (%v,%v), want (%v,%v)", name, present, known, tc.present, tc.known)
		}
	}
}
