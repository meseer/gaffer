package macos

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/term"
)

// ReviewerLogin describes one AI reviewer's login on the runner. Every provider follows the
// same model: log in once per Mac, stored in one file only the runner user can read.
type ReviewerLogin struct {
	Name  string // gaffer auth <Name>
	Label string // display name
	CLI   string // command the runner executes
	File  string // credential file, relative to the runner user's home
	// AltFile is another place the CLI may keep the credential, depending on its version.
	AltFile string
	Status  []string // exits 0 when the CLI is signed in; required with Login
	Login   []string // interactive login run as the runner user; nil if gaffer writes File itself
	OptIn   bool     // not one of the default review backends
	Prompt  string   // what to do while Login runs
}

// ReviewerLogins lists the providers in default review order. The Claude path is also read by
// actions/review-claude and actions/steward-claude.
var ReviewerLogins = []ReviewerLogin{
	{
		Name: "agy", Label: "Antigravity", CLI: "agy",
		File:    ".gemini/antigravity-cli/antigravity-oauth-token",
		AltFile: ".gemini/antigravity-cli/antigravity-oauth-token-unified",
		Login:   []string{"agy", "login"},
		Status:  []string{"agy", "login", "--status"},
		Prompt:  "Open the printed URL in your browser and approve.",
	},
	{
		Name: "claude", Label: "Claude", CLI: "claude",
		File: ".config/gaffer/claude-oauth-token",
	},
	{
		Name: "codex", Label: "Codex", CLI: "codex",
		File:   ".codex/auth.json",
		Login:  []string{"codex", "login", "--device-auth"},
		Status: []string{"codex", "login", "status"},
		Prompt: "Open the printed URL in your browser and enter the code.",
		OptIn:  true,
	},
}

// FindReviewerLogin returns the provider called name.
func FindReviewerLogin(name string) (ReviewerLogin, bool) {
	for _, l := range ReviewerLogins {
		if l.Name == name {
			return l, true
		}
	}
	return ReviewerLogin{}, false
}

// LoginOptions configures setting up one reviewer login for the runner user.
type LoginOptions struct {
	CIUser string
	Force  bool // log in again even if a credential file exists
	DryRun bool
	In     io.Reader
	Out    io.Writer
	// Token supplies the credential for providers without a Login command. It is called
	// only after the runner user and CLI checks pass.
	Token func() (string, error)
}

func asUser(ciUser, ciHome string, command ...string) []string {
	// Same PATH order as the review actions. SSH_CONNECTION makes agy print a login URL
	// instead of opening a browser as the runner user.
	env := []string{"-u", ciUser, "env", "HOME=" + ciHome,
		"PATH=" + path.Join(ciHome, ".local", "bin") + ":" + defaultPathForHome(ciHome), "SSH_CONNECTION=1"}
	return append(env, command...)
}

// LoginStatus reports whether the credential file exists, without prompting for a sudo
// password. It does not prove the credential is still valid. known=false means the runner
// user's home is not readable and sudo is not already authorized.
func (m Manager) LoginStatus(ctx context.Context, ciUser string, l ReviewerLogin) (present, known bool) {
	home, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return false, false
	}
	quiet := executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}
	files := []string{path.Join(home, l.File)}
	if l.AltFile != "" {
		files = append(files, path.Join(home, l.AltFile))
	}
	missing := 0
	for _, file := range files {
		if m.Exec.Run(ctx, quiet, "test", "-s", file) == nil {
			return true, true
		}
		// The file is known to be missing if its nearest existing parent can be searched.
		for dir := path.Dir(file); ; dir = path.Dir(dir) {
			if dir == home || dir == "/" || m.Exec.Run(ctx, quiet, "test", "-e", dir) == nil {
				if m.Exec.Run(ctx, quiet, "test", "-x", dir) == nil {
					missing++
				}
				break
			}
		}
	}
	if missing == len(files) {
		return false, true
	}
	var buf bytes.Buffer
	_ = m.sudoRun(ctx, executil.RunOptions{Stdout: &buf, Stderr: io.Discard}, append([]string{
		"-n", "-u", ciUser, "sh", "-c", `for f; do test -s "$f" && echo yes && exit; done; echo no`, "_"}, files...)...)
	answer := strings.TrimSpace(buf.String())
	return answer == "yes", answer == "yes" || answer == "no"
}

// SetupLogin logs the runner user in to one reviewer and checks that it worked.
func (m Manager) SetupLogin(ctx context.Context, l ReviewerLogin, opts LoginOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	ciUser := opts.CIUser
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	st := term.ForWriter(out)
	if opts.DryRun {
		fmt.Fprintf(out, "%s Would log in to %s for user %q and store it in ~%s/%s\n", st.Dim("[dry-run]"), l.Label, ciUser, ciUser, l.File)
		return nil
	}
	if _, err := m.Exec.Output(ctx, "id", ciUser); err != nil {
		return fmt.Errorf("runner user %q does not exist on this Mac: %w", ciUser, err)
	}
	home, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return err
	}
	file := path.Join(home, l.File)
	if err := m.authorizeSudo(ctx, out,
		fmt.Sprintf("set up the %s login for user %q", l.Label, ciUser),
		[]string{fmt.Sprintf("store it in %s, readable only by %s (sudo -u %s ...)", file, ciUser, ciUser)},
	); err != nil {
		return err
	}
	if !opts.Force {
		if present, _ := m.LoginStatus(ctx, ciUser, l); present {
			fmt.Fprintf(out, "%s %s login already set up for %q\n", st.Green("✓"), l.Label, ciUser)
			return nil
		}
	}
	quiet := executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}
	if err := m.sudoRun(ctx, quiet, asUser(ciUser, home, "sh", "-c", "command -v "+l.CLI)...); err != nil {
		return fmt.Errorf("the %s CLI is not installed for user %q", l.CLI, ciUser)
	}

	if l.Login != nil {
		fmt.Fprintf(out, "%s Logging in to %s as user %q. %s\n", st.Cyan("->"), l.Label, ciUser, l.Prompt)
		if err := m.sudoRun(ctx, executil.RunOptions{Stdin: opts.In, Stdout: out, Stderr: out},
			asUser(ciUser, home, l.Login...)...); err != nil {
			return fmt.Errorf("%s login failed: %w", l.Label, err)
		}
		// Ask the CLI rather than checking its files: where it stores logins can change.
		if err := m.sudoRun(ctx, quiet, asUser(ciUser, home, l.Status...)...); err != nil {
			return fmt.Errorf("%s login finished, but `%s` says user %q is not signed in", l.Label, strings.Join(l.Status, " "), ciUser)
		}
		fmt.Fprintf(out, "%s %s login ready for every runner under %q\n", st.Green("✓"), l.Label, ciUser)
		return nil
	}

	token, err := opts.Token()
	if err != nil {
		return err
	}
	// The token travels on stdin so it never appears in the process list.
	if err := m.sudoRun(ctx, executil.RunOptions{Stdin: strings.NewReader(token + "\n"), Stdout: io.Discard},
		"-u", ciUser, "sh", "-c",
		`mkdir -p "$(dirname "$1")" && umask 077 && cat > "$1.tmp" && mv -f "$1.tmp" "$1"`, "_", file); err != nil {
		return fmt.Errorf("store %s login: %w", l.Label, err)
	}
	if err := m.sudoRun(ctx, quiet, "-u", ciUser, "test", "-s", file); err != nil {
		return fmt.Errorf("%s login was not saved in %s", l.Label, file)
	}
	fmt.Fprintf(out, "%s %s login ready for every runner under %q (%s)\n", st.Green("✓"), l.Label, ciUser, file)
	return nil
}
