package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"time"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/status"
	"github.com/meseer/gaffer/internal/term"
)

func (a *App) runRunnerStatus(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("runner status", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	dir := fs.String("dir", ".", "Repository directory used to highlight the active repo's runner")
	asJSON := fs.Bool("json", false, "Emit structured JSON (used by Claude Code & Antigravity plugins)")
	short := fs.Bool("short", false, "Emit a single compact status line (for tmux, SwiftBar, prompts)")
	watch := fs.Bool("watch", false, "Continuously redraw an ANSI-colored status view")
	interval := fs.Duration("interval", 30*time.Second, "Refresh interval for --watch")
	cacheTTL := fs.Duration("cache-ttl", status.DefaultCacheTTL, "Shared cache TTL across concurrent sessions")
	noCache := fs.Bool("no-cache", false, "Bypass the shared status cache")
	lowDisk := fs.Float64("low-disk-gb", status.DefaultLowDiskGB, "Warn when free disk drops below this many GiB")
	extraCfg := fs.String("config", "", "Optional runners.json path for non-gaffer runners (default ~/.config/gaffer/runners.json)")
	if err := parseFlagsAnyOrder(fs, args); err != nil {
		return err
	}
	if len(fs.Args()) > 1 {
		return fmt.Errorf("unexpected extra arguments: %v", fs.Args()[1:])
	}
	explicitRepo := ""
	if len(fs.Args()) == 1 {
		if _, _, err := gh.ValidateRepo(fs.Args()[0]); err != nil {
			return err
		}
		explicitRepo = fs.Args()[0]
	}

	collector := status.NewCollector(a.Exec)
	opts := status.Options{
		Dir:              *dir,
		ExplicitRepo:     explicitRepo,
		LaunchDaemonsDir: a.LaunchDaemonsDir,
		ExtraConfigPath:  *extraCfg,
		CacheTTL:         *cacheTTL,
		NoCache:          *noCache,
		LowDiskGB:        *lowDisk,
	}

	renderOnce := func(clearScreen bool) error {
		snap, err := collector.Measure(ctx, opts)
		if err != nil {
			return err
		}
		now := time.Now()
		if *asJSON {
			enc := json.NewEncoder(a.Out)
			enc.SetIndent("", "  ")
			return enc.Encode(snap)
		}
		if *short {
			fmt.Fprintln(a.Out, status.FormatShort(snap, now))
			return nil
		}
		if *watch {
			if clearScreen {
				fmt.Fprint(a.Out, "\x1b[2J\x1b[H")
			}
			fmt.Fprint(a.Out, status.FormatWatch(snap, now))
			return nil
		}
		st := term.ForWriter(a.Out)
		summary := status.FormatShort(snap, now)
		summaryStyle := st.Green
		for _, p := range snap.Problems {
			if p.Severity == "error" {
				summaryStyle = st.Red
				break
			}
			if p.Severity == "warning" {
				summaryStyle = st.Yellow
			}
		}
		if len(snap.Runners) == 0 && len(snap.Problems) == 0 {
			summaryStyle = st.Dim
		}
		fmt.Fprintln(a.Out, summaryStyle(summary))
		if len(snap.Runners) > 0 {
			fmt.Fprintln(a.Out)
			var rows [][]term.Cell
			for _, r := range snap.Runners {
				state := r.Status
				stateStyle := st.Red
				if r.Status == "online" {
					if r.Busy {
						state = "busy"
						stateStyle = st.Yellow
					} else {
						state = "idle"
						stateStyle = st.Green
					}
				} else if r.Status == "error" {
					stateStyle = st.Yellow
				}
				queuedCell := term.Cell{Text: fmt.Sprintf("%d", r.Queued), Style: st.Dim}
				if r.Queued > 0 {
					queuedCell.Style = st.Yellow
				}
				jobCell := term.Cell{Text: "-", Style: st.Dim}
				if r.Job != nil {
					ref := r.Job.Branch
					if r.Job.PR != nil {
						ref = fmt.Sprintf("PR #%d", *r.Job.PR)
					}
					jobCell = term.Plain(fmt.Sprintf("%s %s (%s)", r.Job.Workflow, r.Job.Name, ref))
				} else if r.Error != "" {
					jobCell = term.Cell{Text: r.Error, Style: st.Red}
				}
				rows = append(rows, []term.Cell{
					term.Plain(r.Name),
					term.Plain(r.Repo),
					{Text: state, Style: stateStyle},
					queuedCell,
					jobCell,
				})
			}
			term.WriteTable(a.Out, st, []string{"RUNNER", "REPO", "STATUS", "QUEUED", "ACTIVE JOB"}, rows)
		}
		return nil
	}

	if !*watch {
		return renderOnce(false)
	}

	if *interval < 5*time.Second {
		*interval = 5 * time.Second
	}
	if err := renderOnce(true); err != nil {
		fmt.Fprintf(a.Err, "status error: %v\n", err)
	}
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := renderOnce(true); err != nil {
				fmt.Fprintf(a.Err, "status error: %v\n", err)
			}
		}
	}
}
