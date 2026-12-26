package macos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/templates"
	"github.com/meseer/gaffer/internal/term"
)

const (
	PruneDaemonLabel     = "gaffer.prune"
	PruneScriptPath      = "/usr/local/libexec/gaffer-ci-prune.sh"
	PruneSkippedExitCode = 75 // EX_TEMPFAIL: returned when Runner.Worker is active
)

// PruneScheduleOptions controls installing or removing the daily 04:30 LaunchDaemon prune job.
type PruneScheduleOptions struct {
	CIUser   string
	DiagDays int
	DryRun   bool
	Out      io.Writer
	// SkipSudoAuth skips authorizeSudo when already authorized by an outer command (e.g. runner add).
	SkipSudoAuth bool
}

func (m Manager) prunePlistPath() string {
	return filepath.Join(m.daemonsDir(), PruneDaemonLabel+".plist")
}

func (m Manager) pruneScriptDest() string {
	if m.PruneScriptPath != "" {
		return m.PruneScriptPath
	}
	return PruneScriptPath
}

// PruneScheduleStatus returns (plistExists, daemonLoaded) without requiring sudo.
func (m Manager) PruneScheduleStatus(ctx context.Context) (bool, bool) {
	if _, err := os.Stat(m.prunePlistPath()); err != nil {
		return false, false
	}
	_, err := m.Exec.Output(ctx, "launchctl", "print", "system/"+PruneDaemonLabel)
	return true, err == nil
}

// PruneScriptCurrent compares the installed world-readable prune script against
// the current embedded template without requiring sudo.
func (m Manager) PruneScriptCurrent(ctx context.Context, ciUser string, diagDays int) (bool, error) {
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	if diagDays <= 0 {
		diagDays = 14
	}
	ciHome, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return false, err
	}
	want, err := templates.Render("prune.sh.tmpl", templates.PruneScriptData{
		HomeDir:  ciHome,
		DiagDays: diagDays,
	})
	if err != nil {
		return false, err
	}
	got, err := os.ReadFile(m.pruneScriptDest())
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return string(got) == want, nil
}

type exitCoder interface {
	ExitCode() int
}

func isPruneSkipped(err error) bool {
	if err == nil {
		return false
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == PruneSkippedExitCode {
		return true
	}
	var ec exitCoder
	return errors.As(err, &ec) && ec.ExitCode() == PruneSkippedExitCode
}

// Prune runs the generic multi-runner disk prune script immediately (or prints what would go with --dry-run).
func (m Manager) Prune(ctx context.Context, opts PruneOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	ciUser := opts.CIUser
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	days := opts.Days
	if days <= 0 {
		days = 14
	}
	ciHome, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return err
	}
	script, err := templates.Render("prune.sh.tmpl", templates.PruneScriptData{
		HomeDir:  ciHome,
		DiagDays: days,
	})
	if err != nil {
		return err
	}

	st := term.ForWriter(out)
	if opts.DryRun {
		fmt.Fprintf(out, "%s Running prune preview (no files will be deleted) for %s (diag > %dd, npx > 30d, caches > 1024MB, old runner versions)...\n",
			st.Dim("[dry-run]"), ciHome, days)
		// Dry-run reads $CI_HOME as ciUser (via sudo) so it sees exact sizes/ages without deleting anything.
		if err := m.authorizeSudo(ctx, out,
			fmt.Sprintf("preview prunable runner files owned by user %q (read-only dry-run)", ciUser),
			[]string{fmt.Sprintf("run prune script with --dry-run as user %q (sudo -u %s bash -s -- --dry-run)", ciUser, ciUser)},
		); err != nil {
			return err
		}
		err := m.sudoRun(ctx, executil.RunOptions{Stdin: strings.NewReader(script), Stdout: out, Stderr: out},
			"-u", ciUser, "env", "HOME="+ciHome, "CI_HOME="+ciHome, "/bin/bash", "-s", "--", "--dry-run")
		if isPruneSkipped(err) {
			fmt.Fprintf(out, "%s Prune preview skipped: a CI job is currently running (re-run once idle)\n", st.Yellow("!"))
			return nil
		}
		return err
	}

	if err := m.authorizeSudo(ctx, out,
		fmt.Sprintf("prune spent runner versions, old _diag logs, and oversized caches owned by user %q", ciUser),
		[]string{fmt.Sprintf("run gaffer prune script as user %q (sudo -u %s /bin/bash -s)", ciUser, ciUser)},
	); err != nil {
		return err
	}
	if err := m.sudoRun(ctx, executil.RunOptions{Stdin: strings.NewReader(script), Stdout: out, Stderr: out},
		"-u", ciUser, "env", "HOME="+ciHome, "CI_HOME="+ciHome, "/bin/bash", "-s"); err != nil {
		if isPruneSkipped(err) {
			fmt.Fprintf(out, "%s Prune skipped: a CI job is currently running (re-run once idle)\n", st.Yellow("!"))
			return nil
		}
		return err
	}
	fmt.Fprintf(out, "%s Pruned runner caches and logs (>%dd) under %s\n", st.Green("✓"), days, ciHome)
	return nil
}

// InstallPruneSchedule installs the root-owned prune script and daily 04:30 LaunchDaemon (gaffer.prune).
func (m Manager) InstallPruneSchedule(ctx context.Context, opts PruneScheduleOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	ciUser := opts.CIUser
	if ciUser == "" {
		ciUser = DefaultCIUser
	}
	days := opts.DiagDays
	if days <= 0 {
		days = 14
	}
	ciHome, err := m.HomeDir(ctx, ciUser)
	if err != nil {
		return err
	}
	scriptPath := m.pruneScriptDest()
	plistPath := m.prunePlistPath()

	scriptContent, err := templates.Render("prune.sh.tmpl", templates.PruneScriptData{
		HomeDir:  ciHome,
		DiagDays: days,
	})
	if err != nil {
		return err
	}
	plistContent, err := templates.Render("prune.plist.tmpl", templates.PruneDaemonData{
		Label:      PruneDaemonLabel,
		ScriptPath: scriptPath,
		UserName:   ciUser,
		HomeDir:    ciHome,
	})
	if err != nil {
		return err
	}

	st := term.ForWriter(out)
	if opts.DryRun {
		fmt.Fprintf(out, "%s Would install root-owned %s (0755) and daily 04:30 LaunchDaemon %s (UserName=%s)\n",
			st.Dim("[dry-run]"), scriptPath, plistPath, ciUser)
		return nil
	}

	if !opts.SkipSudoAuth {
		if err := m.authorizeSudo(ctx, out,
			fmt.Sprintf("install the daily 04:30 disk prune LaunchDaemon for user %q", ciUser),
			[]string{
				fmt.Sprintf("install %s (sudo install -o root -g wheel -m 0755 ...)", scriptPath),
				fmt.Sprintf("install %s (sudo install -o root -g wheel -m 0644 ...)", plistPath),
				fmt.Sprintf("load LaunchDaemon (sudo launchctl bootstrap system %s)", plistPath),
			},
		); err != nil {
			return err
		}
	}

	tmpScript, err := writeTempFile("gaffer-prune-*.sh", scriptContent)
	if err != nil {
		return err
	}
	defer os.Remove(tmpScript)

	tmpPlist, err := writeTempFile("gaffer-prune-*.plist", plistContent)
	if err != nil {
		return err
	}
	defer os.Remove(tmpPlist)

	fmt.Fprintf(out, "%s Installing daily prune script %s and LaunchDaemon %s...\n", st.Cyan("->"), scriptPath, plistPath)
	if err := m.sudoRun(ctx, executil.RunOptions{}, "mkdir", "-p", filepath.Dir(scriptPath)); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(scriptPath), err)
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "install", "-o", "root", "-g", "wheel", "-m", "0755", tmpScript, scriptPath); err != nil {
		return fmt.Errorf("install prune script %s: %w", scriptPath, err)
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "install", "-o", "root", "-g", "wheel", "-m", "0644", tmpPlist, plistPath); err != nil {
		return fmt.Errorf("install prune LaunchDaemon %s: %w", plistPath, err)
	}
	if err := m.bootoutAndWait(ctx, PruneDaemonLabel); err != nil {
		return err
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "launchctl", "bootstrap", "system", plistPath); err != nil {
		return fmt.Errorf("bootstrap LaunchDaemon %s: %w", PruneDaemonLabel, err)
	}
	fmt.Fprintf(out, "%s Daily disk prune LaunchDaemon %s installed (runs 04:30 daily as %s)\n", st.Green("✓"), PruneDaemonLabel, ciUser)
	return nil
}

// UninstallPruneSchedule unloads and removes the daily 04:30 LaunchDaemon prune job.
func (m Manager) UninstallPruneSchedule(ctx context.Context, opts PruneScheduleOptions) error {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	scriptPath := m.pruneScriptDest()
	plistPath := m.prunePlistPath()
	st := term.ForWriter(out)

	if opts.DryRun {
		fmt.Fprintf(out, "%s Would unload %s and remove %s and %s\n", st.Dim("[dry-run]"), PruneDaemonLabel, plistPath, scriptPath)
		return nil
	}

	if err := m.authorizeSudo(ctx, out,
		"unload and remove the daily disk prune LaunchDaemon",
		[]string{
			fmt.Sprintf("unload LaunchDaemon (sudo launchctl bootout system/%s)", PruneDaemonLabel),
			fmt.Sprintf("remove %s and %s (sudo rm -f ...)", plistPath, scriptPath),
		},
	); err != nil {
		return err
	}
	if err := m.bootoutAndWait(ctx, PruneDaemonLabel); err != nil {
		return err
	}
	if err := m.sudoRun(ctx, executil.RunOptions{}, "rm", "-f", plistPath, scriptPath); err != nil {
		return fmt.Errorf("remove prune files: %w", err)
	}
	fmt.Fprintf(out, "%s Removed daily disk prune LaunchDaemon %s\n", st.Green("✓"), PruneDaemonLabel)
	return nil
}

func writeTempFile(pattern, content string) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
