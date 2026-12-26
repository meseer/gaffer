package ghapp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/meseer/gaffer/internal/executil"
)

const keychainService = "gaffer.review-app"

// Store persists per-account gaffer[bot] review App credentials locally so future
// repositories can configure GAFFER_APP_* with zero browser clicks.
type Store interface {
	Save(ctx context.Context, account string, creds AppCredentials) error
	Load(ctx context.Context, account string) (AppCredentials, bool, error)
	Delete(ctx context.Context, account string) error
	Description() string
}

// DefaultStore uses macOS Keychain when running interactively on darwin (no HomeDir override),
// and a 0600 file under ~/.config/gaffer/apps/ on Linux or in isolated tests.
func DefaultStore(execRunner executil.Runner, homeDir string) Store {
	if execRunner == nil {
		execRunner = executil.OSRunner{}
	}
	if runtime.GOOS == "darwin" && homeDir == "" {
		if _, err := execRunner.LookPath("/usr/bin/security"); err == nil {
			return KeychainStore{Exec: execRunner}
		}
	}
	return FileStore{HomeDir: homeDir}
}

// KeychainStore saves the review App JSON blob in the user's macOS login Keychain
// using `/usr/bin/security -i` over stdin so credentials never appear in process argv.
type KeychainStore struct {
	Exec executil.Runner
}

func (KeychainStore) Description() string { return "macOS Keychain (" + keychainService + ")" }

func (s KeychainStore) Save(ctx context.Context, account string, creds AppCredentials) error {
	account = normalizeAccount(account)
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	hexVal := hex.EncodeToString(raw)
	cmdLine := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", keychainService, account, hexVal)
	return s.Exec.Run(ctx, executil.RunOptions{
		Stdin:  strings.NewReader(cmdLine),
		Stdout: io.Discard,
		Stderr: io.Discard,
	}, "/usr/bin/security", "-i")
}

func (s KeychainStore) Load(ctx context.Context, account string) (AppCredentials, bool, error) {
	account = normalizeAccount(account)
	out, err := s.Exec.Output(ctx, "/usr/bin/security", "find-generic-password", "-s", keychainService, "-a", account, "-w")
	if err != nil {
		return AppCredentials{}, false, nil
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return AppCredentials{}, false, nil
	}
	raw := []byte(trimmed)
	if !strings.HasPrefix(trimmed, "{") {
		if decoded, decErr := hex.DecodeString(trimmed); decErr == nil {
			raw = decoded
		}
	}
	var creds AppCredentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return AppCredentials{}, false, fmt.Errorf("decode stored review App credentials: %w", err)
	}
	return creds, true, nil
}

func (s KeychainStore) Delete(ctx context.Context, account string) error {
	account = normalizeAccount(account)
	_ = s.Exec.Run(ctx, executil.RunOptions{Stdout: io.Discard, Stderr: io.Discard},
		"/usr/bin/security", "delete-generic-password", "-s", keychainService, "-a", account)
	return nil
}

// FileStore stores review App credentials in a 0600 file under ~/.config/gaffer/apps/.
type FileStore struct {
	HomeDir string
}

func (FileStore) Description() string { return "~/.config/gaffer/apps/" }

func (s FileStore) pathFor(account string) (string, error) {
	home := s.HomeDir
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(home, ".config", "gaffer", "apps", normalizeAccount(account)+".json"), nil
}

func (s FileStore) Save(_ context.Context, account string, creds AppCredentials) error {
	p, err := s.pathFor(account)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(p), "app-*.json.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, p)
}

func (s FileStore) Load(_ context.Context, account string) (AppCredentials, bool, error) {
	p, err := s.pathFor(account)
	if err != nil {
		return AppCredentials{}, false, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return AppCredentials{}, false, nil
		}
		return AppCredentials{}, false, err
	}
	var creds AppCredentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return AppCredentials{}, false, fmt.Errorf("parse %s: %w", p, err)
	}
	return creds, true, nil
}

func (s FileStore) Delete(_ context.Context, account string) error {
	p, err := s.pathFor(account)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func normalizeAccount(account string) string {
	s := strings.ToLower(strings.TrimSpace(account))
	s = nonAppNameCharRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_ ")
	if s == "" {
		return "default"
	}
	return s
}
