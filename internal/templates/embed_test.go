package templates

import (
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

	dep, err := Render("dependabot-merge.yml.tmpl", DependabotWorkflowData{Ref: "v0", WorkflowsList: "[Review, CI]"})
	if err != nil {
		t.Fatalf("render dependabot-merge.yml: %v", err)
	}
	if !strings.Contains(dep, "uses: meseer/gaffer/.github/workflows/dependabot-merge.yml@v0") {
		t.Fatalf("missing pinned ref in dependabot-merge.yml:\n%s", dep)
	}
	if !strings.Contains(dep, "workflows: [Review, CI]") {
		t.Fatalf("missing workflow list in dependabot-merge.yml:\n%s", dep)
	}
	if strings.Contains(dep, "secrets: inherit") {
		t.Fatalf("dependabot-merge.yml must never use secrets: inherit")
	}
	for _, wantSecret := range []string{
		"DEPENDABOT_MERGE_TOKEN: ${{ secrets.DEPENDABOT_MERGE_TOKEN }}",
		"DEPENDABOT_APP_ID: ${{ secrets.DEPENDABOT_APP_ID }}",
		"DEPENDABOT_APP_PRIVATE_KEY: ${{ secrets.DEPENDABOT_APP_PRIVATE_KEY }}",
	} {
		if !strings.Contains(dep, wantSecret) {
			t.Fatalf("missing %q in dependabot-merge.yml:\n%s", wantSecret, dep)
		}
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
}
