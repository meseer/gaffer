package status

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/meseer/gaffer/internal/executil"
	"github.com/meseer/gaffer/internal/gh"
	"github.com/meseer/gaffer/internal/macos"
)

const (
	DefaultCacheTTL  = 25 * time.Second
	ErrorCacheTTL    = 10 * time.Second
	DefaultLowDiskGB = 5.0
	MacDataVolume    = "/System/Volumes/Data"
)

// Target identifies one self-hosted runner to monitor.
type Target struct {
	Repo  string `json:"repo"`
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
}

// ActiveJob describes the job currently executing on a busy runner.
type ActiveJob struct {
	Workflow  string `json:"workflow"`
	Name      string `json:"name"`
	PR        *int   `json:"pr"`
	Branch    string `json:"branch"`
	StartedAt string `json:"started_at,omitempty"`
	URL       string `json:"url,omitempty"`
}

// RunnerStatus is one runner's live health reading.
type RunnerStatus struct {
	Repo         string     `json:"repo"`
	Name         string     `json:"name"`
	Label        string     `json:"label,omitempty"`
	DaemonLoaded *bool      `json:"daemon_loaded,omitempty"`
	Status       string     `json:"status"` // "online", "offline", "not registered", "error"
	Busy         bool       `json:"busy"`
	Queued       int        `json:"queued"`
	Job          *ActiveJob `json:"job"`
	Error        string     `json:"error,omitempty"`
}

// Problem highlights an offline runner, poll error, or low disk condition.
type Problem struct {
	Severity string `json:"severity"` // "error" or "warning"
	Kind     string `json:"kind"`     // "runner_offline", "runner_error", "low_disk"
	Repo     string `json:"repo,omitempty"`
	Runner   string `json:"runner,omitempty"`
	Text     string `json:"text"`
}

// Snapshot is the JSON payload emitted by `gaffer runner status --json`.
type Snapshot struct {
	MeasuredAt  string         `json:"measured_at"`
	Cached      bool           `json:"cached"`
	Volume      string         `json:"volume"`
	FreeGB      float64        `json:"free_gb"`
	LowDiskGB   float64        `json:"low_disk_gb"`
	CurrentRepo string         `json:"current_repo,omitempty"`
	Runners     []RunnerStatus `json:"runners"`
	Problems    []Problem      `json:"problems"`
}

type cachedEnvelope struct {
	CacheKey string   `json:"cache_key"`
	HasError bool     `json:"has_error,omitempty"`
	Snapshot Snapshot `json:"snapshot"`
}

// Options configures one status measurement.
type Options struct {
	Dir              string
	ExplicitRepo     string
	LaunchDaemonsDir string
	ExtraConfigPath  string // default: ~/.config/gaffer/runners.json
	CacheDir         string // default: $TMPDIR/gaffer-runner-status-<uid>
	CacheTTL         time.Duration
	NoCache          bool
	Volume           string
	LowDiskGB        float64
	Now              func() time.Time
}

// Collector gathers multi-runner status with a shared per-UID, per-key TTL cache.
type Collector struct {
	Exec executil.Runner
	GH   gh.Client
}

func NewCollector(execRunner executil.Runner) Collector {
	return Collector{
		Exec: execRunner,
		GH:   gh.Client{Exec: execRunner},
	}
}

func DefaultExtraConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "gaffer", "runners.json")
}

func DefaultCacheDir() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("gaffer-runner-status-%d", os.Getuid()))
}

var (
	plistRepoRe   = regexp.MustCompile(`<!--\s*gaffer-repo:\s*([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)\s*-->`)
	plistRunnerRe = regexp.MustCompile(`<!--\s*gaffer-runner:\s*([A-Za-z0-9_.-]+)\s*-->`)
)

// DiscoverTargets collects runners from gaffer LaunchDaemons and optional runners.json.
func DiscoverTargets(launchDaemonsDir, extraConfigPath string) ([]Target, error) {
	if launchDaemonsDir == "" {
		launchDaemonsDir = macos.LaunchDaemonsDir
	}
	seen := make(map[string]bool)
	var targets []Target
	add := func(t Target) {
		key := strings.ToLower(t.Repo) + "|" + strings.ToLower(t.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, t)
	}

	entries, _ := filepath.Glob(filepath.Join(launchDaemonsDir, macos.PlistPrefix+"*.plist"))
	sort.Strings(entries)
	for _, path := range entries {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		label := strings.TrimSuffix(filepath.Base(path), ".plist")
		repoName := strings.TrimPrefix(label, macos.PlistPrefix)
		m := plistRepoRe.FindSubmatch(raw)
		if len(m) != 2 {
			continue
		}
		repo := string(m[1])
		if _, _, err := gh.ValidateRepo(repo); err != nil {
			continue
		}
		name := repoName + "-ci"
		if rm := plistRunnerRe.FindSubmatch(raw); len(rm) == 2 {
			name = string(rm[1])
		}
		add(Target{Repo: repo, Name: name, Label: label})
	}

	if extraConfigPath != "" {
		if raw, err := os.ReadFile(extraConfigPath); err == nil {
			var extras []Target
			if err := json.Unmarshal(raw, &extras); err != nil {
				return nil, fmt.Errorf("parse %s: %w", extraConfigPath, err)
			}
			for i, t := range extras {
				if _, _, err := gh.ValidateRepo(t.Repo); err != nil {
					return nil, fmt.Errorf("%s entry %d: %w", extraConfigPath, i, err)
				}
				if strings.TrimSpace(t.Name) == "" {
					return nil, fmt.Errorf("%s entry %d: runner name is required", extraConfigPath, i)
				}
				add(t)
			}
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read %s: %w", extraConfigPath, err)
		}
	}

	return targets, nil
}

func (c Collector) Measure(ctx context.Context, opts Options) (Snapshot, error) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	lowDisk := opts.LowDiskGB
	if lowDisk <= 0 {
		lowDisk = DefaultLowDiskGB
	}
	vol := opts.Volume
	if vol == "" {
		if _, err := os.Stat(MacDataVolume); err == nil {
			vol = MacDataVolume
		} else {
			vol = "/"
		}
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = DefaultCacheDir()
	}
	extraPath := opts.ExtraConfigPath
	if extraPath == "" {
		extraPath = DefaultExtraConfigPath()
	}

	currentRepo := strings.TrimSpace(opts.ExplicitRepo)
	if currentRepo != "" {
		if _, _, err := gh.ValidateRepo(currentRepo); err != nil {
			return Snapshot{}, err
		}
	} else {
		dir := opts.Dir
		if dir == "" {
			dir = "."
		}
		if detected, err := c.GH.DetectRepoFromGit(ctx, dir); err == nil {
			currentRepo = detected
		}
	}

	targets, err := DiscoverTargets(opts.LaunchDaemonsDir, extraPath)
	if err != nil {
		return Snapshot{}, err
	}

	// F1: When no local targets exist (or an explicit repo is requested), include that repo
	// in the cache key AND store each key in its own file so sessions in different repos
	// never collide or overwrite each other's snapshot.
	scopeRepo := opts.ExplicitRepo
	if scopeRepo == "" && len(targets) == 0 {
		scopeRepo = currentRepo
	}
	cacheKey := buildCacheKey(targets, scopeRepo, vol, lowDisk)
	cachePath := cacheFileForKey(cacheDir, cacheKey)
	if !opts.NoCache {
		if snap, ok := readCache(cachePath, cacheKey, now, ttl); ok {
			snap.Cached = true
			snap.CurrentRepo = currentRepo
			return snap, nil
		}
	}

	type repoReading struct {
		runners []gh.RunnerInfo
		queued  int
		err     error
	}
	prefetched := make(map[string]repoReading)

	// If an explicit --repo (or detected git repo when zero local targets exist) isn't
	// covered by local targets yet, discover its runners from GitHub (preserving errors!).
	hasRepo := func(r string) bool {
		for _, t := range targets {
			if strings.EqualFold(t.Repo, r) {
				return true
			}
		}
		return false
	}
	if currentRepo != "" && !hasRepo(currentRepo) && (opts.ExplicitRepo != "" || len(targets) == 0) {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		ghRunners, rerr := c.GH.Runners(rctx, currentRepo)
		var queued int
		var qerr error
		if rerr == nil {
			queued, qerr = c.queuedCount(rctx, currentRepo)
		}
		cancel()

		if rerr != nil {
			// F2: Never silently report "none registered" when GitHub cannot be read.
			_, repoName, _ := gh.ValidateRepo(currentRepo)
			targets = append(targets, Target{Repo: currentRepo, Name: repoName + "-ci"})
			prefetched[currentRepo] = repoReading{err: rerr}
		} else if len(ghRunners) == 0 {
			if opts.ExplicitRepo != "" {
				_, repoName, _ := gh.ValidateRepo(currentRepo)
				targets = append(targets, Target{Repo: currentRepo, Name: repoName + "-ci"})
				prefetched[currentRepo] = repoReading{runners: ghRunners, queued: queued, err: qerr}
			}
		} else {
			for _, r := range ghRunners {
				targets = append(targets, Target{Repo: currentRepo, Name: r.Name})
			}
			prefetched[currentRepo] = repoReading{runners: ghRunners, queued: queued, err: qerr}
		}
	}

	// Measure disk space and every remaining repo in parallel.
	var (
		freeGB  float64
		diskErr error
		wg      sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		freeGB, diskErr = c.freeDiskGB(ctx, vol)
	}()

	repoSet := make(map[string]bool)
	var repos []string
	for _, t := range targets {
		if !repoSet[t.Repo] {
			repoSet[t.Repo] = true
			if _, ok := prefetched[t.Repo]; !ok {
				repos = append(repos, t.Repo)
			}
		}
	}

	repoReadings := make(map[string]repoReading, len(repoSet))
	for k, v := range prefetched {
		repoReadings[k] = v
	}
	var mu sync.Mutex
	for _, repo := range repos {
		repo := repo
		wg.Add(1)
		go func() {
			defer wg.Done()
			rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			runners, rerr := c.GH.Runners(rctx, repo)
			queued, qerr := c.queuedCount(rctx, repo)
			err := rerr
			if err == nil {
				err = qerr
			}
			mu.Lock()
			repoReadings[repo] = repoReading{runners: runners, queued: queued, err: err}
			mu.Unlock()
		}()
	}
	wg.Wait()

	if diskErr != nil {
		return Snapshot{}, fmt.Errorf("read free disk space on %s: %w", vol, diskErr)
	}

	// Build per-runner status, looking up active jobs for busy runners in parallel.
	results := make([]RunnerStatus, len(targets))
	hasAnyError := false
	for i, t := range targets {
		i, t := i, t
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := RunnerStatus{
				Repo:  t.Repo,
				Name:  t.Name,
				Label: t.Label,
			}
			if t.Label != "" {
				loaded := false
				if _, err := c.Exec.Output(ctx, "launchctl", "print", "system/"+t.Label); err == nil {
					loaded = true
				}
				st.DaemonLoaded = &loaded
			}
			rr := repoReadings[t.Repo]
			if rr.err != nil {
				st.Status = "error"
				st.Error = shortErr(rr.err)
				mu.Lock()
				hasAnyError = true
				mu.Unlock()
				results[i] = st
				return
			}
			st.Queued = rr.queued
			var found *gh.RunnerInfo
			for j := range rr.runners {
				if rr.runners[j].Name == t.Name {
					r := rr.runners[j]
					found = &r
					break
				}
			}
			if found == nil {
				st.Status = "not registered"
				results[i] = st
				return
			}
			st.Status = found.Status
			st.Busy = found.Busy
			if found.Status == "online" && found.Busy {
				jctx, cancel := context.WithTimeout(ctx, 20*time.Second)
				job, _ := c.currentJob(jctx, t.Repo, t.Name)
				cancel()
				st.Job = job
			}
			results[i] = st
		}()
	}
	wg.Wait()

	snap := Snapshot{
		MeasuredAt:  now.Format(time.RFC3339),
		Cached:      false,
		Volume:      vol,
		FreeGB:      freeGB,
		LowDiskGB:   lowDisk,
		CurrentRepo: currentRepo,
		Runners:     results,
		Problems:    evaluateProblems(results, freeGB, lowDisk),
	}

	// S1: Cache healthy snapshots for CacheTTL, and snapshots with errors for a short
	// ErrorCacheTTL (10s) so one bad repo doesn't disable caching for every open session.
	if !opts.NoCache {
		_ = writeCache(cachePath, cacheKey, hasAnyError, snap)
	}
	return snap, nil
}

func evaluateProblems(runners []RunnerStatus, freeGB, lowDiskGB float64) []Problem {
	var problems []Problem
	for _, r := range runners {
		switch r.Status {
		case "online":
			// healthy
		case "error":
			problems = append(problems, Problem{
				Severity: "warning",
				Kind:     "runner_error",
				Repo:     r.Repo,
				Runner:   r.Name,
				Text:     fmt.Sprintf("%s status unavailable (%s)", r.Name, r.Error),
			})
		default:
			problems = append(problems, Problem{
				Severity: "error",
				Kind:     "runner_offline",
				Repo:     r.Repo,
				Runner:   r.Name,
				Text:     fmt.Sprintf("%s %s", r.Name, r.Status),
			})
		}
	}
	if freeGB < lowDiskGB {
		problems = append(problems, Problem{
			Severity: "warning",
			Kind:     "low_disk",
			Text:     fmt.Sprintf("disk low, %.1fG free", freeGB),
		})
	}
	return problems
}

func (c Collector) freeDiskGB(ctx context.Context, vol string) (float64, error) {
	out, err := c.Exec.Output(ctx, "df", "-k", vol)
	if err != nil {
		return 0, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, fmt.Errorf("unexpected df output: %q", out)
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, fmt.Errorf("unexpected df line: %q", lines[len(lines)-1])
	}
	availKiB, err := strconv.ParseFloat(fields[3], 64)
	if err != nil {
		return 0, fmt.Errorf("parse df KiB %q: %w", fields[3], err)
	}
	return availKiB / 1024.0 / 1024.0, nil
}

func (c Collector) queuedCount(ctx context.Context, repo string) (int, error) {
	out, err := c.Exec.Output(ctx, "gh", "run", "list", "--repo", repo, "--status", "queued", "--limit", "100", "--json", "databaseId", "--jq", "length")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("parse queued count %q: %w", out, err)
	}
	return n, nil
}

func (c Collector) currentJob(ctx context.Context, repo, runnerName string) (*ActiveJob, error) {
	out, err := c.Exec.Output(ctx, "gh", "api", "repos/"+repo+"/actions/runs?status=in_progress&per_page=20", "--jq", ".workflow_runs")
	if err != nil {
		return nil, err
	}
	var runs []struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		HeadBranch   string `json:"head_branch"`
		HTMLURL      string `json:"html_url"`
		PullRequests []struct {
			Number int `json:"number"`
		} `json:"pull_requests"`
	}
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		return nil, err
	}
	for _, r := range runs {
		jOut, err := c.Exec.Output(ctx, "gh", "api", fmt.Sprintf("repos/%s/actions/runs/%d/jobs", repo, r.ID), "--jq", ".jobs")
		if err != nil {
			continue
		}
		var jobs []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			RunnerName string `json:"runner_name"`
			StartedAt  string `json:"started_at"`
		}
		if err := json.Unmarshal([]byte(jOut), &jobs); err != nil {
			continue
		}
		for _, j := range jobs {
			if j.Status == "in_progress" && j.RunnerName == runnerName {
				aj := &ActiveJob{
					Workflow:  r.Name,
					Name:      j.Name,
					Branch:    r.HeadBranch,
					StartedAt: j.StartedAt,
					URL:       r.HTMLURL,
				}
				if len(r.PullRequests) > 0 {
					pr := r.PullRequests[0].Number
					aj.PR = &pr
					aj.URL = fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr)
				}
				return aj, nil
			}
		}
	}
	return nil, nil
}

func buildCacheKey(targets []Target, scopeRepo, vol string, lowDisk float64) string {
	var parts []string
	for _, t := range targets {
		parts = append(parts, t.Repo+"|"+t.Name+"|"+t.Label)
	}
	sort.Strings(parts)
	return fmt.Sprintf("v2;%s;%s;%.2f;%s", strings.ToLower(scopeRepo), vol, lowDisk, strings.Join(parts, ","))
}

func cacheFileForKey(cacheDir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(cacheDir, hex.EncodeToString(sum[:8])+".json")
}

func readCache(path, key string, now time.Time, ttl time.Duration) (Snapshot, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, false
	}
	var env cachedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Snapshot{}, false
	}
	if env.CacheKey != key {
		return Snapshot{}, false
	}
	effectiveTTL := ttl
	if env.HasError && effectiveTTL > ErrorCacheTTL {
		effectiveTTL = ErrorCacheTTL
	}
	ts, err := time.Parse(time.RFC3339, env.Snapshot.MeasuredAt)
	if err != nil || now.Sub(ts) > effectiveTTL || now.Before(ts.Add(-5*time.Second)) {
		return Snapshot{}, false
	}
	return env.Snapshot, true
}

func writeCache(path, key string, hasError bool, snap Snapshot) error {
	data, err := json.Marshal(cachedEnvelope{CacheKey: key, HasError: hasError, Snapshot: snap})
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gaffer-status-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func shortErr(err error) string {
	s := strings.TrimSpace(err.Error())
	if len(s) > 80 {
		return s[:80]
	}
	return s
}
