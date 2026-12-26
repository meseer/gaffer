package status

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meseer/gaffer/internal/executil"
)

type fakeExec struct {
	mu      sync.Mutex
	outputs map[string]string
	errs    map[string]error
	calls   []string
}

func (f *fakeExec) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (f *fakeExec) Output(_ context.Context, name string, args ...string) (string, error) {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.mu.Lock()
	f.calls = append(f.calls, k)
	f.mu.Unlock()
	if err, ok := f.errs[k]; ok {
		return "", err
	}
	if v, ok := f.outputs[k]; ok {
		return v, nil
	}
	return "", fmt.Errorf("unexpected command: %s", k)
}
func (f *fakeExec) Run(_ context.Context, _ executil.RunOptions, _ string, _ ...string) error {
	return nil
}

func TestMeasureMultiRunnerCacheAndActiveJob(t *testing.T) {
	daemons := t.TempDir()
	plist := "<!-- gaffer-repo: meseer/fistful-api -->\n<!-- gaffer-runner: fistful-api-ci -->\n"
	if err := os.WriteFile(filepath.Join(daemons, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	extraCfg := filepath.Join(t.TempDir(), "runners.json")
	if err := os.WriteFile(extraCfg, []byte(`[{"repo":"meseer/pitchside","name":"ci-runner"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	cacheDir := t.TempDir()

	fx := &fakeExec{
		outputs: map[string]string{
			"git -C . remote get-url origin": "https://github.com/meseer/fistful-api.git",
			"df -k /":                        "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3 100000000 50000000 36700160 50% /\n",
			"launchctl print system/gaffer.runner.fistful-api":                                                       "state = running",
			"gh api repos/meseer/fistful-api/actions/runners":                                                        `{"runners":[{"id":1,"name":"fistful-api-ci","status":"online","busy":false}]}`,
			"gh run list --repo meseer/fistful-api --status queued --limit 100 --json databaseId --jq length":        "0",
			"gh api repos/meseer/pitchside/actions/runners":                                                          `{"runners":[{"id":2,"name":"ci-runner","status":"online","busy":true}]}`,
			"gh run list --repo meseer/pitchside --status queued --limit 100 --json databaseId --jq length":          "2",
			"gh api repos/meseer/pitchside/actions/runs?status=in_progress&per_page=20 --jq .workflow_runs":          `[{"id":99,"name":"Android","head_branch":"feat","html_url":"https://github.com/meseer/pitchside/actions/runs/99","pull_requests":[{"number":305}]}]`,
			"gh api repos/meseer/pitchside/actions/runs/99/jobs --jq .jobs":                                          `[{"name":"build","status":"in_progress","runner_name":"ci-runner","started_at":"2026-12-26T08:00:00Z"}]`,
		},
	}

	now := time.Date(2026, 12, 26, 8, 12, 0, 0, time.UTC)
	collector := NewCollector(fx)
	opts := Options{
		Dir:              ".",
		LaunchDaemonsDir: daemons,
		ExtraConfigPath:  extraCfg,
		CacheDir:         cacheDir,
		CacheTTL:         25 * time.Second,
		Volume:           "/",
		LowDiskGB:        5.0,
		Now:              func() time.Time { return now },
	}

	snap, err := collector.Measure(context.Background(), opts)
	if err != nil {
		t.Fatalf("first Measure failed: %v", err)
	}
	if snap.Cached {
		t.Fatalf("first Measure should not be cached")
	}
	if len(snap.Runners) != 2 || len(snap.Problems) != 0 {
		t.Fatalf("unexpected runners/problems: %+v", snap)
	}
	short := FormatShort(snap, now)
	if !strings.Contains(short, "runner: fistful-api-ci idle") || !strings.Contains(short, "+1 busy (ci-runner #305)") || !strings.Contains(short, "35G free") {
		t.Fatalf("unexpected short output: %q", short)
	}

	// Second call within TTL must hit the shared cache without calling gh api again.
	callsBefore := len(fx.calls)
	opts.Now = func() time.Time { return now.Add(10 * time.Second) }
	snap2, err := collector.Measure(context.Background(), opts)
	if err != nil {
		t.Fatalf("second Measure failed: %v", err)
	}
	if !snap2.Cached {
		t.Fatalf("expected second Measure within TTL to hit cache")
	}
	for _, c := range fx.calls[callsBefore:] {
		if strings.HasPrefix(c, "gh ") {
			t.Fatalf("cache hit should not call gh: %s", c)
		}
	}
}

func TestMeasureErrorShortCacheAndLowDisk(t *testing.T) {
	daemons := t.TempDir()
	plist := "<!-- gaffer-repo: meseer/fistful-api -->\n<!-- gaffer-runner: fistful-api-ci -->\n"
	if err := os.WriteFile(filepath.Join(daemons, "gaffer.runner.fistful-api.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	cacheDir := t.TempDir()

	fx := &fakeExec{
		outputs: map[string]string{
			"git -C . remote get-url origin":                   "https://github.com/meseer/fistful-api.git",
			"df -k /":                                          "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3 100000000 96000000 4194304 96% /\n",
			"launchctl print system/gaffer.runner.fistful-api": "state = running",
		},
		errs: map[string]error{
			"gh api repos/meseer/fistful-api/actions/runners": fmt.Errorf("gh: HTTP 401"),
		},
	}

	now := time.Date(2026, 12, 26, 8, 12, 0, 0, time.UTC)
	collector := NewCollector(fx)
	opts := Options{
		Dir:              ".",
		LaunchDaemonsDir: daemons,
		CacheDir:         cacheDir,
		CacheTTL:         25 * time.Second,
		Volume:           "/",
		LowDiskGB:        5.0,
		Now:              func() time.Time { return now },
	}
	snap, err := collector.Measure(context.Background(), opts)
	if err != nil {
		t.Fatalf("Measure failed: %v", err)
	}
	if len(snap.Problems) != 2 {
		t.Fatalf("expected runner_error + low_disk problems, got: %+v", snap.Problems)
	}
	if !strings.Contains(FormatShort(snap, now), "status unavailable") {
		t.Fatalf("expected status unavailable, got: %q", FormatShort(snap, now))
	}

	// S1: Within 10s error TTL, cached error is returned without hammering GitHub.
	opts.Now = func() time.Time { return now.Add(5 * time.Second) }
	snap2, err := collector.Measure(context.Background(), opts)
	if err != nil || !snap2.Cached {
		t.Fatalf("expected short error cache hit within 10s, got cached=%v err=%v", snap2.Cached, err)
	}
	// After 11s, error cache expires so recovery is picked up promptly.
	opts.Now = func() time.Time { return now.Add(11 * time.Second) }
	snap3, err := collector.Measure(context.Background(), opts)
	if err != nil || snap3.Cached {
		t.Fatalf("expected error cache to expire after 10s, got cached=%v err=%v", snap3.Cached, err)
	}
}

func TestTwoReposSharingCacheFolderDoNotCollide(t *testing.T) {
	emptyDaemons := t.TempDir()
	missingConfig := filepath.Join(t.TempDir(), "missing.json")
	cacheDir := t.TempDir()

	fx := &fakeExec{
		outputs: map[string]string{
			"git -C /repo/pitchside remote get-url origin":                                                   "https://github.com/meseer/pitchside.git",
			"git -C /repo/gaffer remote get-url origin":                                                      "https://github.com/meseer/gaffer.git",
			"df -k /":                                                                                        "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3 100000000 50000000 36700160 50% /\n",
			"gh api repos/meseer/pitchside/actions/runners":                                                  `{"runners":[{"id":2,"name":"ci-runner","status":"online","busy":false}]}`,
			"gh run list --repo meseer/pitchside --status queued --limit 100 --json databaseId --jq length":  "0",
			"gh api repos/meseer/gaffer/actions/runners":                                                     `{"runners":[]}`,
			"gh run list --repo meseer/gaffer --status queued --limit 100 --json databaseId --jq length":     "0",
		},
	}

	now := time.Date(2026, 12, 26, 8, 12, 0, 0, time.UTC)
	collector := NewCollector(fx)

	// Poll pitchside first.
	pSnap, err := collector.Measure(context.Background(), Options{
		Dir:              "/repo/pitchside",
		LaunchDaemonsDir: emptyDaemons,
		ExtraConfigPath:  missingConfig,
		CacheDir:         cacheDir,
		Volume:           "/",
		Now:              func() time.Time { return now },
	})
	if err != nil || len(pSnap.Runners) != 1 || pSnap.Runners[0].Name != "ci-runner" {
		t.Fatalf("unexpected pitchside snapshot: %+v err=%v", pSnap, err)
	}

	// Poll gaffer next using the SAME cacheDir — must NOT receive pitchside's runner!
	gSnap, err := collector.Measure(context.Background(), Options{
		Dir:              "/repo/gaffer",
		LaunchDaemonsDir: emptyDaemons,
		ExtraConfigPath:  missingConfig,
		CacheDir:         cacheDir,
		Volume:           "/",
		Now:              func() time.Time { return now.Add(2 * time.Second) },
	})
	if err != nil || gSnap.Cached || len(gSnap.Runners) != 0 {
		t.Fatalf("F1: gaffer received wrong cached snapshot: %+v err=%v", gSnap, err)
	}

	// Poll pitchside again — its cache file must STILL be intact (not overwritten by gaffer)!
	pSnap2, err := collector.Measure(context.Background(), Options{
		Dir:              "/repo/pitchside",
		LaunchDaemonsDir: emptyDaemons,
		ExtraConfigPath:  missingConfig,
		CacheDir:         cacheDir,
		Volume:           "/",
		Now:              func() time.Time { return now.Add(4 * time.Second) },
	})
	if err != nil || !pSnap2.Cached || len(pSnap2.Runners) != 1 || pSnap2.Runners[0].Name != "ci-runner" {
		t.Fatalf("F1: pitchside cache was overwritten: %+v err=%v", pSnap2, err)
	}
}

func TestDetectedRepoAuthFailureShowsErrorNotNoneRegistered(t *testing.T) {
	fx := &fakeExec{
		outputs: map[string]string{
			"git -C /repo/gaffer remote get-url origin": "https://github.com/meseer/gaffer.git",
			"df -k /":                                   "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/disk3 100000000 50000000 36700160 50% /\n",
		},
		errs: map[string]error{
			"gh api repos/meseer/gaffer/actions/runners": fmt.Errorf("gh: HTTP 401 Bad credentials"),
		},
	}

	now := time.Date(2026, 12, 26, 8, 12, 0, 0, time.UTC)
	collector := NewCollector(fx)
	snap, err := collector.Measure(context.Background(), Options{
		Dir:              "/repo/gaffer",
		LaunchDaemonsDir: t.TempDir(),
		ExtraConfigPath:  filepath.Join(t.TempDir(), "missing.json"),
		CacheDir:         t.TempDir(),
		Volume:           "/",
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Measure failed: %v", err)
	}
	if len(snap.Runners) != 1 || snap.Runners[0].Status != "error" || len(snap.Problems) != 1 {
		t.Fatalf("F2: expected runner error entry, got: %+v", snap)
	}
	short := FormatShort(snap, now)
	if !strings.Contains(short, "status unavailable") || strings.Contains(short, "none registered") {
		t.Fatalf("F2: expected status unavailable, got: %q", short)
	}
}
