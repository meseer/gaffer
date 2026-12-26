package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
)

// Client wraps the GitHub CLI (`gh`) using the caller's existing authentication.
type Client struct {
	Exec executil.Runner
}

// RepoInfo describes a GitHub repository.
type RepoInfo struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	Owner         struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"owner"`
}

// RunnerInfo describes a self-hosted runner registered on GitHub.
type RunnerInfo struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	OS     string `json:"os"`
	Status string `json:"status"`
	Busy   bool   `json:"busy"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// ReleaseAsset describes a GitHub release asset.
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
}

// Release describes a GitHub release.
type Release struct {
	TagName string         `json:"tag_name"`
	Body    string         `json:"body"`
	Assets  []ReleaseAsset `json:"assets"`
}

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ValidateRepo ensures `owner/repo` is well-formed and safe as a path segment (no `.` or `..`).
func ValidateRepo(repo string) (string, string, error) {
	repo = strings.TrimSpace(repo)
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid repository %q (expected owner/repo)", repo)
	}
	owner, name := parts[0], parts[1]
	for _, seg := range []string{owner, name} {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") || !segmentRe.MatchString(seg) {
			return "", "", fmt.Errorf("invalid repository %q (expected owner/repo)", repo)
		}
	}
	return owner, name, nil
}

// DetectRepoFromGit parses `origin` remote URL in dir to `owner/repo`.
func (c Client) DetectRepoFromGit(ctx context.Context, dir string) (string, error) {
	out, err := c.Exec.Output(ctx, "git", "-C", dir, "remote", "get-url", "origin")
	if err != nil {
		return "", err
	}
	return ParseRemoteURL(strings.TrimSpace(out))
}

var remoteRe = regexp.MustCompile(`(?:github\.com[:/])([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?$`)

// ParseRemoteURL extracts `owner/repo` from HTTPS or SSH GitHub remote URLs.
func ParseRemoteURL(raw string) (string, error) {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 2 {
		return "", fmt.Errorf("could not parse GitHub owner/repo from remote %q", raw)
	}
	if _, _, err := ValidateRepo(m[1]); err != nil {
		return "", err
	}
	return m[1], nil
}

func (c Client) AuthOK(ctx context.Context) error {
	_, err := c.Exec.Output(ctx, "gh", "auth", "status")
	return err
}

func (c Client) Repo(ctx context.Context, repo string) (RepoInfo, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return RepoInfo{}, err
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "repos/"+repo)
	if err != nil {
		return RepoInfo{}, err
	}
	var info RepoInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		return RepoInfo{}, fmt.Errorf("decode repo info: %w", err)
	}
	return info, nil
}

func (c Client) RegistrationToken(ctx context.Context, repo string) (string, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return "", err
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "--method", "POST", "repos/"+repo+"/actions/runners/registration-token", "--jq", ".token")
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(out)
	if tok == "" {
		return "", fmt.Errorf("empty registration token returned for %s", repo)
	}
	return tok, nil
}

func (c Client) RemoveToken(ctx context.Context, repo string) (string, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return "", err
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "--method", "POST", "repos/"+repo+"/actions/runners/remove-token", "--jq", ".token")
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(out)
	if tok == "" {
		return "", fmt.Errorf("empty remove token returned for %s", repo)
	}
	return tok, nil
}

func (c Client) Runners(ctx context.Context, repo string) ([]RunnerInfo, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return nil, err
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "repos/"+repo+"/actions/runners")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Runners []RunnerInfo `json:"runners"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		return nil, fmt.Errorf("decode runners: %w", err)
	}
	return resp.Runners, nil
}

func (c Client) LatestRunnerRelease(ctx context.Context) (Release, error) {
	out, err := c.Exec.Output(ctx, "gh", "api", "repos/actions/runner/releases/latest")
	if err != nil {
		return Release{}, err
	}
	var rel Release
	if err := json.Unmarshal([]byte(out), &rel); err != nil {
		return Release{}, fmt.Errorf("decode actions/runner release: %w", err)
	}
	return rel, nil
}

func (c Client) SetVariable(ctx context.Context, repo, name, value string) error {
	if _, _, err := ValidateRepo(repo); err != nil {
		return err
	}
	return c.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard}, "gh", "variable", "set", name, "--repo", repo, "--body", value)
}

func (c Client) DeleteVariable(ctx context.Context, repo, name string) error {
	if _, _, err := ValidateRepo(repo); err != nil {
		return err
	}
	return c.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard}, "gh", "variable", "delete", name, "--repo", repo)
}

func (c Client) Variables(ctx context.Context, repo string) (map[string]string, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return nil, err
	}
	out, err := c.Exec.Output(ctx, "gh", "variable", "list", "--repo", repo, "--json", "name,value")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, err
	}
	res := make(map[string]string, len(rows))
	for _, r := range rows {
		res[r.Name] = r.Value
	}
	return res, nil
}

func (c Client) SecretNames(ctx context.Context, repo string) (map[string]bool, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return nil, err
	}
	out, err := c.Exec.Output(ctx, "gh", "secret", "list", "--repo", repo, "--json", "name")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(rows))
	for _, r := range rows {
		res[r.Name] = true
	}
	return res, nil
}

func (c Client) SetSecret(ctx context.Context, repo, name, value string) error {
	if _, _, err := ValidateRepo(repo); err != nil {
		return err
	}
	return c.Exec.Run(ctx, executil.RunOptions{
		Stdin:  strings.NewReader(value),
		Stdout: io.Discard,
	}, "gh", "secret", "set", name, "--repo", repo)
}

func (c Client) DependabotSecretNames(ctx context.Context, repo string) (map[string]bool, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return nil, err
	}
	out, err := c.Exec.Output(ctx, "gh", "secret", "list", "--app", "dependabot", "--repo", repo, "--json", "name")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, err
	}
	res := make(map[string]bool, len(rows))
	for _, r := range rows {
		res[r.Name] = true
	}
	return res, nil
}

func (c Client) SetDependabotSecret(ctx context.Context, repo, name, value string) error {
	if _, _, err := ValidateRepo(repo); err != nil {
		return err
	}
	return c.Exec.Run(ctx, executil.RunOptions{
		Stdin:  strings.NewReader(value),
		Stdout: io.Discard,
	}, "gh", "secret", "set", name, "--app", "dependabot", "--repo", repo)
}

// RepoHasFile reports whether path exists on the repository's default branch via GitHub API.
func (c Client) RepoHasFile(ctx context.Context, repo, path string) bool {
	if _, _, err := ValidateRepo(repo); err != nil {
		return false
	}
	path = strings.TrimLeft(strings.TrimSpace(path), "/")
	if path == "" {
		return false
	}
	_, err := c.Exec.Output(ctx, "gh", "api", "repos/"+repo+"/contents/"+path, "--jq", ".type")
	return err == nil
}

// OwnerType returns "Organization" or "User" for a GitHub repository owner.
func (c Client) OwnerType(ctx context.Context, owner string) (string, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" || strings.ContainsAny(owner, "/\\ ") {
		return "", fmt.Errorf("invalid owner %q", owner)
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "users/"+owner, "--jq", ".type")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Labels returns the set of existing label names (lowercased) on repo.
func (c Client) Labels(ctx context.Context, repo string) (map[string]bool, error) {
	if _, _, err := ValidateRepo(repo); err != nil {
		return nil, err
	}
	out, err := c.Exec.Output(ctx, "gh", "api", "repos/"+repo+"/labels", "--paginate", "--jq", ".[].name")
	if err != nil {
		return nil, err
	}
	res := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			res[strings.ToLower(name)] = true
		}
	}
	return res, nil
}

// CreateLabel creates a repository label on GitHub.
func (c Client) CreateLabel(ctx context.Context, repo, name, color, description string) error {
	if _, _, err := ValidateRepo(repo); err != nil {
		return err
	}
	args := []string{
		"api", "--method", "POST", "repos/" + repo + "/labels",
		"-f", "name=" + name,
		"-f", "color=" + color,
	}
	if description != "" {
		args = append(args, "-f", "description="+description)
	}
	return c.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard}, "gh", args...)
}
