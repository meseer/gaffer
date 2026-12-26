package status

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// PrimaryRunner selects the most relevant runner for single-line summaries:
// current repo's runner first, otherwise first unhealthy, otherwise first busy, otherwise first.
func PrimaryRunner(snap Snapshot) *RunnerStatus {
	if len(snap.Runners) == 0 {
		return nil
	}
	if snap.CurrentRepo != "" {
		for i := range snap.Runners {
			if strings.EqualFold(snap.Runners[i].Repo, snap.CurrentRepo) {
				return &snap.Runners[i]
			}
		}
	}
	for i := range snap.Runners {
		if snap.Runners[i].Status != "online" {
			return &snap.Runners[i]
		}
	}
	for i := range snap.Runners {
		if snap.Runners[i].Busy {
			return &snap.Runners[i]
		}
	}
	return &snap.Runners[0]
}

// FormatShort renders a compact single-line summary for tmux, SwiftBar, shell prompts, and Agy hooks.
func FormatShort(snap Snapshot, now time.Time) string {
	freeStr := fmt.Sprintf("%dG free", int(math.Floor(snap.FreeGB)))
	if snap.FreeGB < snap.LowDiskGB {
		freeStr = fmt.Sprintf("%.1fG free", snap.FreeGB)
	}
	if len(snap.Runners) == 0 {
		prefix := ""
		if snap.FreeGB < snap.LowDiskGB {
			prefix = "⚠ "
		}
		return fmt.Sprintf("%srunner: none registered · %s", prefix, freeStr)
	}

	primary := PrimaryRunner(snap)
	hasProblem := len(snap.Problems) > 0
	prefix := ""
	if hasProblem {
		prefix = "⚠ "
	}

	var parts []string
	state := primary.Status
	if primary.Status == "online" {
		if primary.Busy {
			state = "busy"
		} else {
			state = "idle"
		}
	} else if primary.Status == "error" {
		return fmt.Sprintf("⚠ runner: status unavailable (%s)", primary.Error)
	}

	head := fmt.Sprintf("%srunner: %s %s", prefix, primary.Name, state)
	parts = append(parts, head)

	if primary.Job != nil {
		ref := primary.Job.Branch
		if primary.Job.PR != nil {
			ref = fmt.Sprintf("PR #%d", *primary.Job.PR)
		}
		elapsed := elapsedMinutes(primary.Job.StartedAt, now)
		if elapsed != "" {
			parts = append(parts, fmt.Sprintf("%s %s (%s, %s)", primary.Job.Workflow, primary.Job.Name, ref, elapsed))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s (%s)", primary.Job.Workflow, primary.Job.Name, ref))
		}
	}

	// Summarize other runners on the same Mac if any exist.
	var otherOffline, otherBusy []string
	otherIdle := 0
	for _, r := range snap.Runners {
		if r.Repo == primary.Repo && r.Name == primary.Name {
			continue
		}
		if r.Status != "online" {
			otherOffline = append(otherOffline, r.Name)
		} else if r.Busy {
			label := r.Name
			if r.Job != nil && r.Job.PR != nil {
				label = fmt.Sprintf("%s #%d", r.Name, *r.Job.PR)
			}
			otherBusy = append(otherBusy, label)
		} else {
			otherIdle++
		}
	}
	if len(otherOffline) > 0 {
		parts = append(parts, fmt.Sprintf("%d other offline (%s)", len(otherOffline), strings.Join(otherOffline, ", ")))
	} else if len(otherBusy) > 0 {
		parts = append(parts, fmt.Sprintf("+%d busy (%s)", len(otherBusy), strings.Join(otherBusy, ", ")))
	} else if otherIdle > 0 {
		parts = append(parts, fmt.Sprintf("+%d idle", otherIdle))
	}

	parts = append(parts, fmt.Sprintf("%d queued", primary.Queued))
	parts = append(parts, freeStr)
	return strings.Join(parts, " · ")
}

// FormatWatch renders an ANSI-colored live panel for `gaffer runner status --watch`.
func FormatWatch(snap Snapshot, now time.Time) string {
	const (
		reset     = "\x1b[0m"
		bold      = "\x1b[1m"
		dim       = "\x1b[2m"
		turquoise = "\x1b[38;2;64;224;208m"
		yellow    = "\x1b[33m"
		red       = "\x1b[31m"
	)

	color := turquoise
	for _, p := range snap.Problems {
		if p.Severity == "error" {
			color = red
			break
		}
		if p.Severity == "warning" {
			color = yellow
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s%s%s%s\n", bold, color, FormatShort(snap, now), reset)
	if len(snap.Runners) > 1 {
		b.WriteString("\n")
		for _, r := range snap.Runners {
			rc := turquoise
			state := r.Status
			if r.Status == "online" {
				if r.Busy {
					state = "busy"
				} else {
					state = "idle"
				}
			} else if r.Status == "error" {
				rc = yellow
			} else {
				rc = red
			}
			line := fmt.Sprintf("  %s%-20s %-10s%s %s(%s, %d queued)%s", rc, r.Name, state, reset, dim, r.Repo, r.Queued, reset)
			if r.Job != nil {
				ref := r.Job.Branch
				if r.Job.PR != nil {
					ref = fmt.Sprintf("PR #%d", *r.Job.PR)
				}
				line += fmt.Sprintf("  %s %s (%s)", r.Job.Workflow, r.Job.Name, ref)
			}
			b.WriteString(line + "\n")
		}
	}
	fmt.Fprintf(&b, "%sUpdated %s (Ctrl+C to quit)%s\n", dim, now.Local().Format("15:04:05"), reset)
	return b.String()
}

func elapsedMinutes(startedAt string, now time.Time) string {
	if startedAt == "" {
		return ""
	}
	ts, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return ""
	}
	mins := int(math.Round(now.Sub(ts).Minutes()))
	if mins < 0 {
		mins = 0
	}
	return fmt.Sprintf("%dm", mins)
}
