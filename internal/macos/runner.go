package macos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/templates"
	"github.com/meseer/gaffer/internal/term"
)

const (
	DefaultCIUser         = "ci"
	LaunchDaemonsDir      = "/Library/LaunchDaemons"
	PlistPrefix           = "gaffer.runner."
	RejectForksScriptPath = "/usr/local/libexec/gaffer-reject-forks.sh"
)

// AddOptions configures registering a headless macOS self-hosted runner.
type AddOptions struct {
	Repo            string
	CIUser          string
	RunnerName      string
	SourceRunnerDir string
	SetReviewRunner *bool // nil = true for private repos, false for public repos
	NoPruneSchedule bool  // opt out of auto-installing the daily 04:30 disk prune LaunchDaemon
	AllowPublic     bool
	DryRun          bool
	Out             io.Writer
	HTTPClient      *http.Client
	OnlineTimeout   time.Duration
	PollInterval    time.Duration
}

// RemoveOptions configures cleanly removing a gaffer-managed runner.
type RemoveOptions struct {
	Repo   string
	CIUser string
	DryRun bool
	Out    io.Writer
}

// PruneOptions configures pruning stale runner diag logs.
type PruneOptions struct {
	CIUser string
	Days   int
	DryRun bool
	Out    io.Writer
}

// ManagedRunner summarizes a local gaffer LaunchDaemon runner.
type ManagedRunner struct {
	Label      string
	Repo       string
	PlistPath  string
	RunnerDir  string
	RunnerName string
	DaemonUp   bool
	GitHub     *gh.RunnerInfo
}

// Manager operates macOS LaunchDaemon runners under the headless `ci` user.
type Manager struct {
	Exec                  executil.Runner
	GH                    gh.Client
	LaunchDaemonsDir      string
	PruneScriptPath       string // optional override for tests
	RejectForksScriptPath string // optional override for tests
	Arch                  string
}

func NewManager(execRunner executil.Runner) Manager {
	return Manager{
		Exec:             execRunner,
		GH:               gh.Client{Exec: execRunner},
		LaunchDaemonsDir: LaunchDaemonsDir,
		Arch:             runtime.GOARCH,
	}
}

func (m Manager) daemonsDir() string {
	if m.LaunchDaemonsDir != "" {
		return m.LaunchDaemonsDir
	}
	return LaunchDaemonsDir
}

func (m Manager) rejectForksScriptDest() string {
	if m.RejectForksScriptPath != "" {
		return m.RejectForksScriptPath
	}
	return RejectForksScriptPath
}

func (m Manager) runnerArchName() (string, error) {
	arch := m.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	switch arch {
	case "arm64":
		return "osx-arm64", nil
	case "amd64":
		return "osx-x64", nil
	default:
		return "", fmt.Errorf("unsupported macOS architecture %q", arch)
	}
}

func RunnerLabel(repoName string) string {
	return PlistPrefix + repoName
}

func RunnerLabels(runnerName string, arch string) []string {
	archLabel := "ARM64"
	if arch == "amd64" {
		archLabel = "X64"
	}
	return []string{"self-hosted", "macOS", archLabel, runnerName}
}

func (m Manager) HomeDir(ctx context.Context, user string) (string, error) {
	if user == DefaultCIUser {
		return "/Users/ci", nil
	}
	out, err := m.Exec.Output(ctx, "dscl", ".", "-read", "/Users/"+user, "NFSHomeDirectory")
	if err != nil {
		return "", fmt.Errorf("lookup home dir for %q: %w", user, err)
	}
	fields := strings.Fields(out)
	if len(fields) < 2 {
		return "", fmt.Errorf("unexpected dscl output for %q: %q", user, out)
	}
	return fields[len(fields)-1], nil
}

// SelectRunnerAsset finds the macOS tarball and expected SHA-256 for the host architecture.
func SelectRunnerAsset(rel gh.Release, archName string) (gh.ReleaseAsset, string, error) {
	prefix := "actions-runner-" + archName + "-"
	for _, a := range rel.Assets {
		if strings.HasPrefix(a.Name, prefix) && strings.HasSuffix(a.Name, ".tar.gz") {
			sha := extractAssetSHA(rel.Body, a)
			if sha == "" {
				return gh.ReleaseAsset{}, "", fmt.Errorf("no SHA-256 digest found for %s", a.Name)
			}
			return a, sha, nil
		}
	}
	return gh.ReleaseAsset{}, "", fmt.Errorf("no %s tarball found in actions/runner %s", archName, rel.TagName)
}

func extractAssetSHA(body string, asset gh.ReleaseAsset) string {
	if strings.HasPrefix(strings.ToLower(asset.Digest), "sha256:") {
		return strings.ToLower(strings.TrimPrefix(asset.Digest, "sha256:"))
	}
	re := regexp.MustCompile(`(?i)\b([0-9a-f]{64})\s+` + regexp.QuoteMeta(asset.Name))
	if m := re.FindStringSubmatch(body); len(m) == 2 {
		return strings.ToLower(m[1])
	}
	re2 := regexp.MustCompile(`(?is)<!--\s*BEGIN SHA[^>]*-->\s*([0-9a-f]{64})\s*<!--\s*END SHA`)
	if idx := strings.Index(body, asset.Name); idx >= 0 {
		window := body[max(0, idx-200):min(len(body), idx+200)]
		if m := re2.FindStringSubmatch(window); len(m) == 2 {
			return strings.ToLower(m[1])
		}
		hexRe := regexp.MustCompile(`\b([0-9a-f]{64})\b`)
		if m := hexRe.FindStringSubmatch(window); len(m) == 2 {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

func defaultPathForHome(ciHome string) string {
	return "/opt/homebrew/bin:" + filepath.Join(ciHome, ".local", "bin") + ":/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
}

// sudoRun executes a privileged command from Dir="/" so `sudo -u <ciUser>`
// never fails with `current working directory: Permission denied` when gaffer
// is invoked from a private home directory like /Users/<user>.
func (m Manager) sudoRun(ctx context.Context, opts executil.RunOptions, args ...string) error {
	if opts.Dir == "" {
		opts.Dir = "/"
	}
	return m.Exec.Run(ctx, opts, "sudo", args...)
}

func (m Manager) authorizeSudo(ctx context.Context, out io.Writer, reason string, commands []string) error {
	st := term.ForWriter(out)
	fmt.Fprintf(out, "%s\n", st.BoldYellow(fmt.Sprintf("sudo is required to %s:", reason)))
	for _, c := range commands {
		fmt.Fprintf(out, "  %s %s\n", st.Yellow("-"), c)
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "-v"); err != nil {
		return fmt.Errorf("sudo authorization failed: %w", err)
	}
	return nil
}

// Add registers a headless LaunchDaemon runner under the `ci` user for opts.Repo.
func (m Manager) Add(ctx context.Context, opts AddOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	_, repoName, err := gh.ValidateRepo(opts.Repo)
	if err != nil {
		return err
	}
	ciUser := opts.CIUser
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	runnerName := opts.RunnerName
	if runnerName == "" {
		runnerName = repoName + "-ci"
	}

	// 1. Check repo visibility (guard public repos!).
	repoInfo, err := m.GH.Repo(ctx, opts.Repo)
	if err != nil {
		return fmt.Errorf("inspect repository %s: %w", opts.Repo, err)
	}
	if !repoInfo.Private {
		if !opts.AllowPublic {
			return fmt.Errorf(
				"refusing to attach a self-hosted runner to public repo %s without --allow-public.\n"+
					"Public repos with self-hosted runners MUST enable:\n"+
					"  Settings -> Actions -> General -> Require approval for all outside collaborators\n"+
					"Once enabled, re-run with --allow-public",
				opts.Repo,
			)
		}
		policy, err := m.GH.ForkPRApprovalPolicy(ctx, opts.Repo)
		if err != nil {
			return fmt.Errorf("verify fork PR approval policy on public repo %s: %w", opts.Repo, err)
		}
		if policy != "all_external_contributors" {
			return fmt.Errorf(
				"refusing to attach a self-hosted runner to public repo %s: fork PR approval policy is %q, must be \"all_external_contributors\".\n"+
					"Enable it first:\n"+
					"  gh api -X PUT repos/%s/actions/permissions/fork-pr-contributor-approval -f approval_policy=all_external_contributors",
				opts.Repo, policy, opts.Repo,
			)
		}
	}

	// 2. Verify ci user exists.
	if _, err := m.Exec.Output(ctx, "id", ciUser); err != nil {
		return fmt.Errorf("headless runner user %q does not exist on this Mac: %w", ciUser, err)
	}
	ciHome, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return err
	}
	sourceRunner := opts.SourceRunnerDir
	if sourceRunner == "" {
		sourceRunner = filepath.Join(ciHome, "actions-runner")
	} else {
		absSource, err := filepath.Abs(sourceRunner)
		if err != nil {
			return fmt.Errorf("resolve --source-runner %q: %w", sourceRunner, err)
		}
		sourceRunner = absSource
	}

	archName, err := m.runnerArchName()
	if err != nil {
		return err
	}
	rel, err := m.GH.LatestRunnerRelease(ctx)
	if err != nil {
		return fmt.Errorf("fetch latest actions/runner release: %w", err)
	}
	asset, expectedSHA, err := SelectRunnerAsset(rel, archName)
	if err != nil {
		return err
	}

	runnerDir := filepath.Join(ciHome, "runners", repoName)
	cacheDir := filepath.Join(ciHome, ".cache", "actions-runner")
	cachedTarball := filepath.Join(cacheDir, asset.Name)
	label := RunnerLabel(repoName)
	plistPath := filepath.Join(m.daemonsDir(), label+".plist")
	labels := RunnerLabels(runnerName, m.Arch)

	// Guard against two different owners sharing the same repo name on one Mac.
	if existingPlist, err := os.ReadFile(plistPath); err == nil {
		if match := plistRepoRe.FindSubmatch(existingPlist); len(match) == 2 && string(match[1]) != opts.Repo {
			return fmt.Errorf("LaunchDaemon %s already belongs to %s, not %s", label, string(match[1]), opts.Repo)
		}
	}

	hookJobStarted := ""
	var rejectForksScript string
	if !repoInfo.Private {
		hookJobStarted = m.rejectForksScriptDest()
		rejectForksScript, err = templates.Render("reject-forks.sh.tmpl", nil)
		if err != nil {
			return err
		}
	}

	plistContent, err := templates.Render("launchdaemon.plist.tmpl", templates.LaunchDaemonData{
		Repo:           opts.Repo,
		RunnerName:     runnerName,
		Label:          label,
		UserName:       ciUser,
		HomeDir:        ciHome,
		WorkingDir:     runnerDir,
		HookJobStarted: hookJobStarted,
	})
	if err != nil {
		return err
	}

	setReviewRunner := repoInfo.Private
	setPublicModelRunners := !repoInfo.Private
	if opts.SetReviewRunner != nil {
		setReviewRunner = *opts.SetReviewRunner
		if !*opts.SetReviewRunner {
			setPublicModelRunners = false
		}
	}

	st := term.ForWriter(out)
	step := func(format string, args ...any) {
		fmt.Fprintf(out, "%s %s\n", st.Cyan("->"), fmt.Sprintf(format, args...))
	}

	installPrune := !opts.NoPruneSchedule
	if installPrune {
		if exists, loaded := m.PruneScheduleStatus(ctx); exists && loaded {
			if current, err := m.PruneScriptCurrent(ctx, ciUser, 14); err == nil && current {
				installPrune = false
			}
		}
	}

	if opts.DryRun {
		tag := st.Dim("[dry-run]")
		fmt.Fprintf(out, "%s Repository:        %s (private=%v)\n", tag, opts.Repo, repoInfo.Private)
		fmt.Fprintf(out, "%s Runner release:    %s (%s, sha256=%s...)\n", tag, rel.TagName, asset.Name, expectedSHA[:12])
		fmt.Fprintf(out, "%s Runner dir:        %s (owner=%s)\n", tag, runnerDir, ciUser)
		fmt.Fprintf(out, "%s Runner labels:     %s\n", tag, strings.Join(labels, ","))
		fmt.Fprintf(out, "%s LaunchDaemon:      %s\n", tag, plistPath)
		if hookJobStarted != "" {
			fmt.Fprintf(out, "%s Fork guard hook:   %s (root-owned ACTIONS_RUNNER_HOOK_JOB_STARTED)\n", tag, hookJobStarted)
		}
		fmt.Fprintf(out, "%s Daily disk prune:  %v (%s)\n", tag, installPrune, m.prunePlistPath())
		fmt.Fprintf(out, "%s Set REVIEW_RUNNER: %v (after runner is online)\n", tag, setReviewRunner)
		if setPublicModelRunners {
			fmt.Fprintf(out, "%s Set model vars:    ANTIGRAVITY_RUNNER, CLAUDE_RUNNER (Prepare/Verdict stay on ubuntu-latest)\n", tag)
		}
		fmt.Fprintf(out, "\n%s\n%s", st.Dim("--- "+plistPath+" ---"), plistContent)
		return nil
	}

	sudoCommands := []string{
		fmt.Sprintf("prepare and register %s (sudo -u %s ...)", runnerDir, ciUser),
		fmt.Sprintf("copy .path/.env and runsvc.sh into %s (sudo -u %s cp ...)", runnerDir, ciUser),
	}
	if hookJobStarted != "" {
		sudoCommands = append(sudoCommands,
			fmt.Sprintf("install root-owned fork-rejection hook %s (sudo install -o root -g wheel -m 0755 ...)", hookJobStarted),
		)
	}
	sudoCommands = append(sudoCommands,
		fmt.Sprintf("install %s (sudo install -o root -g wheel -m 0644 ...)", plistPath),
		fmt.Sprintf("load LaunchDaemon (sudo launchctl bootstrap system %s)", plistPath),
	)
	if installPrune {
		sudoCommands = append(sudoCommands,
			fmt.Sprintf("install daily 04:30 disk prune script (%s) and LaunchDaemon (%s)", m.pruneScriptDest(), m.prunePlistPath()),
		)
	}
	if err := m.authorizeSudo(ctx, out,
		fmt.Sprintf("install and start the headless LaunchDaemon runner as user %q", ciUser),
		sudoCommands,
	); err != nil {
		return err
	}

	// 3. Check whether this runner directory is already configured (idempotent re-run after partial failure).
	alreadyConfigured := m.sudoRun(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard},
		"-u", ciUser, "test", "-f", filepath.Join(runnerDir, ".runner")) == nil

	if alreadyConfigured {
		step("Existing runner config found at %s/.runner; skipping unpack and config.sh", runnerDir)
		fmt.Fprintf(out, "   %s\n", st.Dim(fmt.Sprintf("(run `gaffer runner remove %s` first if you need a clean reinstall)", opts.Repo)))
	} else {
		// 4. Mint short-lived registration token as the current user.
		step("Minting registration token for %s...", opts.Repo)
		token, err := m.GH.RegistrationToken(ctx, opts.Repo)
		if err != nil {
			return fmt.Errorf("mint registration token: %w", err)
		}

		// 5. Download & verify tarball if not already cached under ci's cache dir.
		needDownload := true
		if err := m.sudoRun(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}, "-u", ciUser, "test", "-f", cachedTarball); err == nil {
			var shaBuf bytes.Buffer
			if err := m.sudoRun(ctx, executil.RunOptions{Stdout: &shaBuf, Stderr: io.Discard}, "-u", ciUser, "shasum", "-a", "256", cachedTarball); err == nil {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(shaBuf.String())), expectedSHA) {
					needDownload = false
					step("Reusing cached %s (SHA-256 verified)", asset.Name)
				}
			}
		}

		if needDownload {
			step("Downloading %s (%s)...", asset.Name, rel.TagName)
			tempTarball, err := downloadAndVerify(ctx, opts.HTTPClient, asset.BrowserDownloadURL, expectedSHA)
			if err != nil {
				return err
			}
			defer os.Remove(tempTarball)
			if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "mkdir", "-p", cacheDir); err != nil {
				return err
			}
			if err := m.sudoRun(ctx, executil.RunOptions{}, "install", "-o", ciUser, "-m", "0644", tempTarball, cachedTarball); err != nil {
				return err
			}
		}

		// 6. Unpack runner into /Users/ci/runners/<repo>.
		step("Preparing %s as user %s...", runnerDir, ciUser)
		if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "mkdir", "-p", runnerDir); err != nil {
			return err
		}
		if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "tar", "-xzf", cachedTarball, "-C", runnerDir); err != nil {
			return fmt.Errorf("extract runner tarball: %w", err)
		}

		// 7. Register runner as ci (token passed via env, never interpolated in shell).
		step("Registering runner %q (%s)...", runnerName, strings.Join(labels, ","))
		if err := m.sudoRun(ctx, executil.RunOptions{},
			"-u", ciUser, "env", "HOME="+ciHome, "RUNNER_TOKEN="+token,
			"sh", "-c", `cd "$1" && shift && ./config.sh --token "$RUNNER_TOKEN" "$@"`, "_",
			runnerDir,
			"--url", "https://github.com/"+opts.Repo,
			"--name", runnerName,
			"--labels", strings.Join(labels, ","),
			"--unattended",
			"--replace",
		); err != nil {
			return fmt.Errorf("configure runner: %w", err)
		}
	}

	// 8. AFTER config.sh: copy .path (and .env if present) from source runner, or write default .path.
	// Also copy bin/runsvc.sh -> runsvc.sh (runsvc.sh reads .path; run.sh ignores it).
	step("Configuring .path and runsvc.sh...")
	srcPath := filepath.Join(sourceRunner, ".path")
	dstPath := filepath.Join(runnerDir, ".path")
	if err := m.sudoRun(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}, "-u", ciUser, "test", "-f", srcPath); err == nil {
		if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "cp", srcPath, dstPath); err != nil {
			return fmt.Errorf("copy .path from %s: %w", sourceRunner, err)
		}
	} else {
		if err := m.sudoRun(ctx, executil.RunOptions{Stdin: strings.NewReader(defaultPathForHome(ciHome) + "\n"), Stdout: io.Discard},
			"-u", ciUser, "tee", dstPath); err != nil {
			return fmt.Errorf("write default .path: %w", err)
		}
	}
	srcEnv := filepath.Join(sourceRunner, ".env")
	if err := m.sudoRun(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard}, "-u", ciUser, "test", "-f", srcEnv); err == nil {
		if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "cp", srcEnv, filepath.Join(runnerDir, ".env")); err != nil {
			return fmt.Errorf("copy .env from %s: %w", sourceRunner, err)
		}
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "-u", ciUser, "cp",
		filepath.Join(runnerDir, "bin", "runsvc.sh"),
		filepath.Join(runnerDir, "runsvc.sh"),
	); err != nil {
		return fmt.Errorf("install runsvc.sh: %w", err)
	}

	// 8b. On public repos, install root-owned ACTIONS_RUNNER_HOOK_JOB_STARTED hook before bootstrapping.
	if hookJobStarted != "" {
		step("Installing root-owned fork-rejection hook %s...", hookJobStarted)
		tmpHook, err := writeTempFile("gaffer-reject-forks-*.sh", rejectForksScript)
		if err != nil {
			return err
		}
		defer os.Remove(tmpHook)
		if err := m.sudoRun(ctx, executil.RunOptions{}, "mkdir", "-p", filepath.Dir(hookJobStarted)); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(hookJobStarted), err)
		}
		if err := m.sudoRun(ctx, executil.RunOptions{}, "install", "-o", "root", "-g", "wheel", "-m", "0755", tmpHook, hookJobStarted); err != nil {
			return fmt.Errorf("install fork-rejection hook %s: %w", hookJobStarted, err)
		}
	}

	// 9. Install LaunchDaemon plist, wait for any prior instance to bootout, and bootstrap it.
	step("Installing LaunchDaemon %s...", plistPath)
	tmpPlist, err := os.CreateTemp("", "gaffer-plist-*.plist")
	if err != nil {
		return err
	}
	tmpPlistPath := tmpPlist.Name()
	defer os.Remove(tmpPlistPath)
	if _, err := tmpPlist.WriteString(plistContent); err != nil {
		tmpPlist.Close()
		return err
	}
	tmpPlist.Close()

	if err := m.sudoRun(ctx, executil.RunOptions{}, "install", "-o", "root", "-g", "wheel", "-m", "0644", tmpPlistPath, plistPath); err != nil {
		return fmt.Errorf("install LaunchDaemon plist: %w", err)
	}
	if err := m.bootoutAndWait(ctx, label); err != nil {
		return err
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "launchctl", "bootstrap", "system", plistPath); err != nil {
		return fmt.Errorf("bootstrap LaunchDaemon %s: %w", label, err)
	}

	// 9b. Auto-install or update daily 04:30 disk prune daemon once per Mac (unless opted out).
	// Failure here warns rather than aborting, since the runner daemon is already started.
	if installPrune {
		if err := m.InstallPruneSchedule(ctx, PruneScheduleOptions{
			CIUser:       ciUser,
			DiagDays:     14,
			Out:          out,
			SkipSudoAuth: true,
		}); err != nil {
			fmt.Fprintf(out, "%s Daily disk prune daemon skipped: %v (run `gaffer runner prune --install` later)\n", st.Yellow("!"), err)
		}
	}

	// 10. Wait for runner to come online in GitHub BEFORE setting REVIEW_RUNNER.
	timeout := opts.OnlineTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	interval := opts.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	step("Waiting for %s to come online...", runnerName)
	deadline := time.Now().Add(timeout)
	online := false
	for {
		if runners, err := m.GH.Runners(ctx, opts.Repo); err == nil {
			for _, r := range runners {
				if r.Name == runnerName && r.Status == "online" {
					online = true
					break
				}
			}
		}
		if online || !time.Now().Before(deadline) {
			break
		}
		time.Sleep(interval)
	}
	if !online {
		return fmt.Errorf(
			"runner %q did not come online within %s; REVIEW_RUNNER was not changed.\n"+
				"Check logs at %s and %s",
			runnerName, timeout,
			filepath.Join(runnerDir, "stdout.log"),
			filepath.Join(runnerDir, "stderr.log"),
		)
	}

	// 11. Runner is online: set REVIEW_RUNNER (private repos) or model-only runner vars (public repos).
	if setReviewRunner {
		labelsJSON, _ := json.Marshal(labels)
		step("Setting repo variable REVIEW_RUNNER=%s...", string(labelsJSON))
		if err := m.GH.SetVariable(ctx, opts.Repo, "REVIEW_RUNNER", string(labelsJSON)); err != nil {
			return fmt.Errorf("runner is online, but setting REVIEW_RUNNER failed: %w", err)
		}
	} else if setPublicModelRunners {
		labelsJSON, _ := json.Marshal(labels)
		for _, varName := range []string{"ANTIGRAVITY_RUNNER", "CLAUDE_RUNNER"} {
			step("Setting repo variable %s=%s...", varName, string(labelsJSON))
			if err := m.GH.SetVariable(ctx, opts.Repo, varName, string(labelsJSON)); err != nil {
				return fmt.Errorf("runner is online, but setting %s failed: %w", varName, err)
			}
		}
	}

	fmt.Fprintf(out, "%s Runner %q is online for %s!\n", st.Green("✓"), runnerName, opts.Repo)
	return nil
}

func (m Manager) bootoutAndWait(ctx context.Context, label string) error {
	if _, err := m.Exec.Output(ctx, "launchctl", "print", "system/"+label); err != nil {
		return nil // Not currently loaded.
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "launchctl", "bootout", "system/"+label); err != nil {
		return fmt.Errorf("unload LaunchDaemon %s: %w", label, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := m.Exec.Output(ctx, "launchctl", "print", "system/"+label); err != nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("LaunchDaemon %s did not finish unloading within 5s", label)
}

var plistRepoRe = regexp.MustCompile(`<!--\s*gaffer-repo:\s*([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)\s*-->`)
var plistRunnerRe = regexp.MustCompile(`<!--\s*gaffer-runner:\s*([A-Za-z0-9_.-]+)\s*-->`)
var plistWorkDirRe = regexp.MustCompile(`<key>WorkingDirectory</key>\s*<string>([^<]+)</string>`)

// List discovers all gaffer-managed LaunchDaemons and enriches them with GitHub status.
func (m Manager) List(ctx context.Context) ([]ManagedRunner, error) {
	entries, err := filepath.Glob(filepath.Join(m.daemonsDir(), PlistPrefix+"*.plist"))
	if err != nil {
		return nil, err
	}
	var out []ManagedRunner
	for _, path := range entries {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		base := filepath.Base(path)
		label := strings.TrimSuffix(base, ".plist")
		repoName := strings.TrimPrefix(label, PlistPrefix)
		item := ManagedRunner{
			Label:      label,
			PlistPath:  path,
			RunnerName: repoName + "-ci",
		}
		if match := plistRepoRe.FindSubmatch(raw); len(match) == 2 {
			item.Repo = string(match[1])
		}
		if match := plistRunnerRe.FindSubmatch(raw); len(match) == 2 {
			item.RunnerName = string(match[1])
		}
		if match := plistWorkDirRe.FindSubmatch(raw); len(match) == 2 {
			item.RunnerDir = string(match[1])
		}
		if _, err := m.Exec.Output(ctx, "launchctl", "print", "system/"+label); err == nil {
			item.DaemonUp = true
		}
		if item.Repo != "" {
			if runners, err := m.GH.Runners(ctx, item.Repo); err == nil {
				for i := range runners {
					if runners[i].Name == item.RunnerName {
						r := runners[i]
						item.GitHub = &r
						break
					}
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// Remove cleanly unloads the LaunchDaemon, unregisters the runner in GitHub,
// removes REVIEW_RUNNER if it still points at this runner, and deletes its directory.
func (m Manager) Remove(ctx context.Context, opts RemoveOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	_, repoName, err := gh.ValidateRepo(opts.Repo)
	if err != nil {
		return err
	}
	ciUser := opts.CIUser
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	label := RunnerLabel(repoName)
	plistPath := filepath.Join(m.daemonsDir(), label+".plist")

	// Safety guard (F2): require the LaunchDaemon plist to exist and its gaffer-repo
	// marker to match opts.Repo exactly BEFORE running anything with sudo.
	plistRaw, err := os.ReadFile(plistPath)
	if err != nil {
		return fmt.Errorf("no gaffer-managed runner plist found at %s for %s: %w", plistPath, opts.Repo, err)
	}
	match := plistRepoRe.FindSubmatch(plistRaw)
	if len(match) != 2 || string(match[1]) != opts.Repo {
		found := "<missing>"
		if len(match) == 2 {
			found = string(match[1])
		}
		return fmt.Errorf("refusing to remove %s: plist belongs to %s, not %s", label, found, opts.Repo)
	}

	runnerName := repoName + "-ci"
	if rm := plistRunnerRe.FindSubmatch(plistRaw); len(rm) == 2 {
		runnerName = string(rm[1])
	}

	ciHome, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return err
	}
	runnersParent := filepath.Clean(filepath.Join(ciHome, "runners"))
	runnerDir := filepath.Clean(filepath.Join(runnersParent, repoName))
	if filepath.Dir(runnerDir) != runnersParent || filepath.Base(runnerDir) != repoName {
		return fmt.Errorf("refusing unsafe runner directory %q (parent must be %q)", runnerDir, runnersParent)
	}

	st := term.ForWriter(out)
	if opts.DryRun {
		fmt.Fprintf(out, "%s Would unload %s, unregister from %s, clean REVIEW_RUNNER if matching, delete %s, and remove %s\n",
			st.Dim("[dry-run]"), label, opts.Repo, runnerDir, plistPath)
		return nil
	}

	if err := m.authorizeSudo(ctx, out,
		"unload and remove the headless LaunchDaemon runner",
		[]string{
			fmt.Sprintf("unload LaunchDaemon (sudo launchctl bootout system/%s)", label),
			fmt.Sprintf("unregister runner in %s as user %q (sudo -u %s ... ./config.sh remove)", runnerDir, ciUser, ciUser),
			fmt.Sprintf("delete %s and %s (sudo rm ...)", runnerDir, plistPath),
		},
	); err != nil {
		return err
	}

	// Step 1: Unload LaunchDaemon (safe to repeat if already unloaded).
	fmt.Fprintf(out, "%s Unloading LaunchDaemon %s...\n", st.Cyan("->"), label)
	if err := m.bootoutAndWait(ctx, label); err != nil {
		return err
	}

	// Step 2: Unregister in GitHub if .runner still exists (safe to repeat if already unregistered).
	hasRunnerConfig := m.sudoRun(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard},
		"-u", ciUser, "test", "-f", filepath.Join(runnerDir, ".runner")) == nil
	if hasRunnerConfig {
		fmt.Fprintf(out, "%s Unregistering runner from %s...\n", st.Cyan("->"), opts.Repo)
		token, err := m.GH.RemoveToken(ctx, opts.Repo)
		if err != nil {
			return fmt.Errorf("fetch remove token for %s (re-run `gaffer runner remove %s` once fixed): %w", opts.Repo, opts.Repo, err)
		}
		if err := m.sudoRun(ctx, executil.RunOptions{},
			"-u", ciUser, "env", "HOME="+ciHome, "REMOVE_TOKEN="+token,
			"sh", "-c", `cd "$1" && ./config.sh remove --token "$REMOVE_TOKEN"`, "_",
			runnerDir,
		); err != nil {
			return fmt.Errorf("unregister runner %s in GitHub (re-run `gaffer runner remove %s` once fixed): %w", label, opts.Repo, err)
		}
	}

	// Step 3: Delete runner variables if they still hold the labels `add` wrote for this runner.
	vars, err := m.GH.Variables(ctx, opts.Repo)
	if err != nil {
		return fmt.Errorf("read repository variables on %s (re-run `gaffer runner remove %s` once fixed): %w", opts.Repo, opts.Repo, err)
	}
	armJSON, _ := json.Marshal(RunnerLabels(runnerName, "arm64"))
	x64JSON, _ := json.Marshal(RunnerLabels(runnerName, "amd64"))
	for _, varName := range []string{"REVIEW_RUNNER", "ANTIGRAVITY_RUNNER", "CLAUDE_RUNNER"} {
		if current, exists := vars[varName]; exists {
			if strings.TrimSpace(current) == string(armJSON) || strings.TrimSpace(current) == string(x64JSON) {
				fmt.Fprintf(out, "%s Deleting %s variable on %s...\n", st.Cyan("->"), varName, opts.Repo)
				if err := m.GH.DeleteVariable(ctx, opts.Repo, varName); err != nil {
					return fmt.Errorf("delete %s on %s (re-run `gaffer runner remove %s` once fixed): %w", varName, opts.Repo, opts.Repo, err)
				}
			}
		}
	}

	// Step 4: Remove runner directory, then delete the plist LAST so failed earlier steps stay repeatable.
	fmt.Fprintf(out, "%s Removing %s...\n", st.Cyan("->"), runnerDir)
	if err := m.sudoRun(ctx, executil.RunOptions{}, "rm", "-rf", runnerDir); err != nil {
		return err
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "rm", "-f", plistPath); err != nil {
		return fmt.Errorf("remove plist %s: %w", plistPath, err)
	}
	fmt.Fprintf(out, "%s Removed runner %s\n", st.Green("✓"), label)
	return nil
}

func downloadAndVerify(ctx context.Context, client *http.Client, url, expectedSHA string) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: unexpected HTTP %d", url, resp.StatusCode)
	}
	f, err := os.CreateTemp("", "gaffer-runner-*.tar.gz")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", fmt.Errorf("save runner tarball: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expectedSHA) {
		os.Remove(f.Name())
		return "", fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s", url, got, expectedSHA)
	}
	return f.Name(), nil
}
