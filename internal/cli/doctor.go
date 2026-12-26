package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/macos"
)

func (a *App) runDoctor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(a.Err)
	ciUser := fs.String("ci-user", macos.DefaultCIUser, "Headless macOS runner user")
	if err := fs.Parse(args); err != nil {
		return err
	}

	client := gh.Client{Exec: a.Exec}
	mgr := macos.NewManager(a.Exec)
	ok := true

	check := func(name string, err error, detail string) {
		if err != nil {
			ok = false
			fmt.Fprintf(a.Out, "✗ %-24s %v\n", name, err)
		} else {
			fmt.Fprintf(a.Out, "✓ %-24s %s\n", name, detail)
		}
	}
	warn := func(name, detail string) {
		fmt.Fprintf(a.Out, "! %-24s %s\n", name, detail)
	}

	// 1. gh CLI & auth
	if _, err := a.Exec.LookPath("gh"); err != nil {
		check("gh CLI", err, "")
	} else if err := client.AuthOK(ctx); err != nil {
		check("gh auth", err, "")
	} else {
		check("gh auth", nil, "authenticated")
	}

	// 2. Headless ci user
	if _, err := a.Exec.Output(ctx, "id", *ciUser); err != nil {
		check("runner user ("+*ciUser+")", err, "")
	} else {
		check("runner user ("+*ciUser+")", nil, "present")
	}

	// 3. Free disk space on /
	if dfOut, err := a.Exec.Output(ctx, "df", "-h", "/"); err == nil {
		lines := strings.Split(strings.TrimSpace(dfOut), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 4 {
				check("disk space (/)", nil, fields[3]+" available")
			}
		}
	}

	// 4. Managed LaunchDaemon runners
	if runners, err := mgr.List(ctx); err == nil {
		if len(runners) == 0 {
			warn("gaffer runners", "none registered yet (run `gaffer runner add <owner/repo>`)")
		} else {
			online := 0
			for _, r := range runners {
				if r.DaemonUp && r.GitHub != nil && r.GitHub.Status == "online" {
					online++
				}
			}
			check("gaffer runners", nil, fmt.Sprintf("%d/%d online", online, len(runners)))
		}
	}

	// 5. Optional repository checks (explicit arg or current git repo)
	repo, repoErr := a.resolveRepo(ctx, fs.Args())
	if repoErr == nil && repo != "" {
		fmt.Fprintf(a.Out, "\nRepository: %s\n", repo)
		if info, err := client.Repo(ctx, repo); err != nil {
			check("repo access", err, "")
		} else {
			vis := "private"
			if !info.Private {
				vis = "public"
			}
			check("repo visibility", nil, vis)
		}

		if runners, err := client.Runners(ctx, repo); err != nil {
			check("repo runners", err, "")
		} else if len(runners) == 0 {
			warn("repo runners", "none registered (run `gaffer runner add "+repo+"`)")
		} else {
			var parts []string
			for _, r := range runners {
				parts = append(parts, fmt.Sprintf("%s=%s", r.Name, r.Status))
			}
			check("repo runners", nil, strings.Join(parts, ", "))
		}

		if vars, err := client.Variables(ctx, repo); err == nil {
			if v, exists := vars["REVIEW_RUNNER"]; exists {
				check("REVIEW_RUNNER var", nil, v)
			} else {
				warn("REVIEW_RUNNER var", "unset (Prepare/Verdict will run on ubuntu-latest)")
			}
		}

		if secrets, err := client.SecretNames(ctx, repo); err == nil {
			if secrets["CLAUDE_CODE_OAUTH_TOKEN"] {
				check("CLAUDE_CODE_OAUTH_TOKEN", nil, "configured")
			} else {
				warn("CLAUDE_CODE_OAUTH_TOKEN", "not set (Claude Actions reviewer will be skipped)")
			}
		}
	}

	if !ok {
		return fmt.Errorf("doctor found one or more failing checks")
	}
	return nil
}
