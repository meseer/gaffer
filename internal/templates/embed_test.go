package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderWorkflowTemplates(t *testing.T) {
	review, err := Render("review.yml.tmpl", WorkflowData{Ref: "v0.1.0-rc1"})
	if err != nil {
		t.Fatalf("render review.yml: %v", err)
	}
	if !strings.Contains(review, "uses: meseer/gaffer/.github/workflows/review.yml@v0.1.0-rc1") {
		t.Fatalf("missing pinned ref in review.yml:\n%s", review)
	}
	if strings.Contains(review, "secrets: inherit") {
		t.Fatalf("review.yml must never use secrets: inherit")
	}
	if !strings.Contains(review, "CLAUDE_CODE_OAUTH_TOKEN: ${{ secrets.CLAUDE_CODE_OAUTH_TOKEN }}") {
		t.Fatalf("missing explicit CLAUDE_CODE_OAUTH_TOKEN in review.yml:\n%s", review)
	}
	if !strings.Contains(review, "GAFFER_APP_PRIVATE_KEY: ${{ secrets.GAFFER_APP_PRIVATE_KEY }}") {
		t.Fatalf("missing explicit GAFFER_APP_PRIVATE_KEY in review.yml:\n%s", review)
	}

	retry, err := Render("review-retry.yml.tmpl", WorkflowData{Ref: "v0"})
	if err != nil {
		t.Fatalf("render review-retry.yml: %v", err)
	}
	if !strings.Contains(retry, "uses: meseer/gaffer/.github/workflows/review-retry.yml@v0") {
		t.Fatalf("missing pinned ref in review-retry.yml:\n%s", retry)
	}
	if !strings.Contains(retry, "GAFFER_APP_ID: ${{ secrets.GAFFER_APP_ID }}") {
		t.Fatalf("missing explicit GAFFER_APP_ID in review-retry.yml:\n%s", retry)
	}

	steward, err := Render("steward.yml.tmpl", WorkflowData{Ref: "v0"})
	if err != nil {
		t.Fatalf("render steward.yml: %v", err)
	}
	if !strings.Contains(steward, "uses: meseer/gaffer/.github/workflows/steward.yml@v0") {
		t.Fatalf("missing pinned ref in steward.yml:\n%s", steward)
	}
	if strings.Contains(steward, "secrets: inherit") {
		t.Fatalf("steward.yml must never use secrets: inherit")
	}
	if !strings.Contains(steward, "LINEAR_STEWARD_CLIENT_ID: ${{ secrets.LINEAR_STEWARD_CLIENT_ID }}") {
		t.Fatalf("missing explicit LINEAR_STEWARD_CLIENT_ID in steward.yml:\n%s", steward)
	}
}

func TestRenderLaunchDaemonPlist(t *testing.T) {
	plist, err := Render("launchdaemon.plist.tmpl", LaunchDaemonData{
		Repo:       "meseer/fistful-api",
		RunnerName: "custom-ci",
		Label:      "gaffer.runner.fistful-api",
		UserName:   "ci",
		HomeDir:    "/Users/ci",
		WorkingDir: "/Users/ci/runners/fistful-api",
	})
	if err != nil {
		t.Fatalf("render plist: %v", err)
	}
	for _, want := range []string{
		"<!-- gaffer-repo: meseer/fistful-api -->",
		"<!-- gaffer-runner: custom-ci -->",
		"<string>/Users/ci/runners/fistful-api/runsvc.sh</string>",
		"<key>HOME</key><string>/Users/ci</string>",
		"<key>ACTIONS_RUNNER_SVC</key><string>1</string>",
		"<key>UserName</key><string>ci</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}

	pruneScript, err := Render("prune.sh.tmpl", PruneScriptData{HomeDir: "/Users/ci", DiagDays: 14})
	if err != nil {
		t.Fatalf("render prune.sh.tmpl: %v", err)
	}
	for _, want := range []string{"pgrep -qx Runner.Worker", "DIAG_DAYS=\"${DIAG_DAYS:-14}\"", ".bun/install/cache"} {
		if !strings.Contains(pruneScript, want) {
			t.Errorf("prune.sh.tmpl missing %q", want)
		}
	}

	prunePlist, err := Render("prune.plist.tmpl", PruneDaemonData{
		Label:      "gaffer.prune",
		ScriptPath: "/usr/local/libexec/gaffer-ci-prune.sh",
		UserName:   "ci",
		HomeDir:    "/Users/ci",
	})
	if err != nil {
		t.Fatalf("render prune.plist.tmpl: %v", err)
	}
	for _, want := range []string{"<string>gaffer.prune</string>", "<string>/usr/local/libexec/gaffer-ci-prune.sh</string>", "<string>--log</string>", "<integer>4</integer>", "<integer>30</integer>"} {
		if !strings.Contains(prunePlist, want) {
			t.Errorf("prune.plist.tmpl missing %q:\n%s", want, prunePlist)
		}
	}

	pubPlist, err := Render("launchdaemon.plist.tmpl", LaunchDaemonData{
		Repo:           "meseer/gaffer",
		RunnerName:     "gaffer-ci",
		Label:          "gaffer.runner.gaffer",
		UserName:       "ci",
		HomeDir:        "/Users/ci",
		WorkingDir:     "/Users/ci/runners/gaffer",
		HookJobStarted: "/usr/local/libexec/gaffer-reject-forks.sh",
	})
	if err != nil {
		t.Fatalf("render public plist: %v", err)
	}
	if !strings.Contains(pubPlist, "<key>ACTIONS_RUNNER_HOOK_JOB_STARTED</key><string>/usr/local/libexec/gaffer-reject-forks.sh</string>") {
		t.Errorf("public plist missing ACTIONS_RUNNER_HOOK_JOB_STARTED:\n%s", pubPlist)
	}
	if strings.Contains(plist, "ACTIONS_RUNNER_HOOK_JOB_STARTED") {
		t.Errorf("private plist should not set ACTIONS_RUNNER_HOOK_JOB_STARTED")
	}
}

func TestRejectForksHookBehavior(t *testing.T) {
	script, err := Render("reject-forks.sh.tmpl", nil)
	if err != nil {
		t.Fatalf("render reject-forks.sh.tmpl: %v", err)
	}
	dir := t.TempDir()
	hookPath := filepath.Join(dir, "gaffer-reject-forks.sh")
	if err := os.WriteFile(hookPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		eventName string
		payload   string
		wantOK    bool
	}{
		{
			name:      "same-repo pull_request allowed",
			eventName: "pull_request",
			payload:   `{"repository":{"full_name":"meseer/gaffer"},"pull_request":{"head":{"repo":{"full_name":"meseer/gaffer"}}}}`,
			wantOK:    true,
		},
		{
			name:      "fork pull_request rejected",
			eventName: "pull_request",
			payload:   `{"repository":{"full_name":"meseer/gaffer"},"pull_request":{"head":{"repo":{"full_name":"evil/gaffer"}}}}`,
			wantOK:    false,
		},
		{
			name:      "deleted-fork pull_request rejected",
			eventName: "pull_request",
			payload:   `{"repository":{"full_name":"meseer/gaffer"},"pull_request":{"head":{"repo":null}}}`,
			wantOK:    false,
		},
		{
			name:      "fork workflow_run rejected",
			eventName: "workflow_run",
			payload:   `{"repository":{"full_name":"meseer/gaffer"},"workflow_run":{"head_repository":{"full_name":"evil/gaffer"}}}`,
			wantOK:    false,
		},
		{
			name:      "same-repo push allowed",
			eventName: "push",
			payload:   `{"repository":{"full_name":"meseer/gaffer"}}`,
			wantOK:    true,
		},
		{
			name:      "same-repo issue_comment allowed",
			eventName: "issue_comment",
			payload:   `{"repository":{"full_name":"meseer/gaffer"},"issue":{"number":11,"pull_request":{}}}`,
			wantOK:    true,
		},
		{
			name:      "missing payload fails closed",
			eventName: "pull_request",
			payload:   "",
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eventPath := ""
			if tc.payload != "" {
				eventPath = filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".json")
				if err := os.WriteFile(eventPath, []byte(tc.payload), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("/bin/bash", "-e", hookPath)
			cmd.Env = []string{
				"PATH=/usr/bin:/bin",
				"GITHUB_REPOSITORY=meseer/gaffer",
				"GITHUB_EVENT_NAME=" + tc.eventName,
				"GITHUB_EVENT_PATH=" + eventPath,
			}
			out, err := cmd.CombinedOutput()
			if tc.wantOK && err != nil {
				t.Fatalf("expected hook to allow %s, got err=%v output=%s", tc.name, err, string(out))
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("expected hook to reject %s, but it exited 0 (output=%s)", tc.name, string(out))
			}
		})
	}
}
