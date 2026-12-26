package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/status"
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
		fmt.Fprintln(a.Out, status.FormatShort(snap, now))
		if len(snap.Runners) > 0 {
			fmt.Fprintln(a.Out)
			tw := tabwriter.NewWriter(a.Out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "RUNNER\tREPO\tSTATUS\tQUEUED\tACTIVE JOB")
			for _, r := range snap.Runners {
				state := r.Status
				if r.Status == "online" {
					if r.Busy {
						state = "busy"
					} else {
						state = "idle"
					}
				}
				jobDesc := "-"
				if r.Job != nil {
					ref := r.Job.Branch
					if r.Job.PR != nil {
						ref = fmt.Sprintf("PR #%d", *r.Job.PR)
					}
					jobDesc = fmt.Sprintf("%s %s (%s)", r.Job.Workflow, r.Job.Name, ref)
				} else if r.Error != "" {
					jobDesc = r.Error
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", r.Name, r.Repo, state, r.Queued, jobDesc)
			}
			return tw.Flush()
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
