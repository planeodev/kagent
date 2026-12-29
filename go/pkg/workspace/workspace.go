// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

// Package workspace owns repository initialization and its durable receipt.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"

	"buf.build/go/protovalidate"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
	"github.com/kagent-dev/kagent/go/pkg/logging"
)

// StartupTimeout bounds the checkout of ONE repository. Preparing N repositories
// is bounded by StartupBudget(N), which is N per-repository budgets: every
// repository gets its own full StartupTimeout (a large first clone cannot starve
// a later one) and the whole preparation is cut off at the sum. One repository
// without a dir keeps the single three-minute budget of v1.1.1.
const StartupTimeout = 3 * time.Minute

// MaxRepositories is the most repositories one workspace may select. The CRD
// schema (spec.workspace.repositories maxItems) and the compiled-config
// protobuf validation (adk.proto) repeat this literal because markers cannot
// reference a constant; the tests keep the three in step.
const MaxRepositories = 8

// StartupBudget is the time allowed to prepare n repositories: n times
// StartupTimeout. The platform wakeup probe is derived from it.
func StartupBudget(n int) time.Duration {
	return time.Duration(max(n, 1)) * StartupTimeout
}

const stateDirectory = ".kagent-workspace"

var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

var diagnosticURLPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s]+`)

// receiptRepository records one prepared repository. The receipt is written
// outside the checkout and never contains a credential.
type receiptRepository struct {
	URL    string `json:"url"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
	Dir    string `json:"dir"`
}

// receipt is /data/.kagent-workspace/complete.json (and prepared.json while
// unfinished). Version 1 (kagent v1.1.1) holds one commit for the workspace
// root; version 2 lists every repository. Version 1 is still read, so a
// workspace prepared by v1.1.1 is never fetched again after an upgrade.
type receipt struct {
	Version      int                 `json:"version"`
	Input        string              `json:"input"`
	Commit       string              `json:"commit,omitempty"`
	Repositories []receiptRepository `json:"repositories,omitempty"`
}

const maxReceiptBytes = 64 << 10

// Path is the repository root shared by a runtime and its subagents.
func Path(dataDir string) string { return filepath.Join(dataDir, "workspace") }

// ValidateDir checks one repository directory: a clean relative path below the
// workspace root. Empty is valid here (the root) and is constrained by Validate.
func ValidateDir(dir string) error {
	if dir == "" {
		return nil
	}
	if len(dir) > 256 || !dirPattern.MatchString(dir) {
		return fmt.Errorf("workspace dir %q must be a clean relative path (letters, digits, '.', '_', '-' per segment separated by '/'; no absolute path, '..', '.', trailing '/' or backslash; no segment may start with '.')", dir)
	}
	return nil
}

var dirPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// Validate checks the repository list without contacting Git or reading
// credentials: each source, then the rules that span entries. One repository
// may omit dir (it is checked out at the workspace root, as in v1.1.1); with
// several repositories every dir is required, unique, and no dir may equal or
// contain another (a checkout would otherwise overwrite or nest in another).
func Validate(configs []*configv1.GitWorkspaceConfig) error {
	if len(configs) > MaxRepositories {
		return fmt.Errorf("workspace supports at most %d repositories", MaxRepositories)
	}
	for i, config := range configs {
		if config == nil {
			return fmt.Errorf("workspace repository %d is empty", i)
		}
		if err := ValidateSource(config); err != nil {
			return err
		}
		if len(configs) > 1 && config.Dir == "" {
			return fmt.Errorf("workspace repositories[%d].dir is required when more than one repository is configured", i)
		}
	}
	for i, a := range configs {
		for _, b := range configs[:i] {
			switch {
			case a.Dir == b.Dir:
				return fmt.Errorf("workspace dir %q is used by more than one repository", a.Dir)
			case strings.HasPrefix(a.Dir, b.Dir+"/"):
				return fmt.Errorf("workspace dir %q is inside the dir %q of another repository", a.Dir, b.Dir)
			case strings.HasPrefix(b.Dir, a.Dir+"/"):
				return fmt.Errorf("workspace dir %q is inside the dir %q of another repository", b.Dir, a.Dir)
			}
		}
	}
	return nil
}

// ValidateSource checks one repository on its own (URL, ref, dir syntax).
func ValidateSource(config *configv1.GitWorkspaceConfig) error {
	// The explicit dir check first: it names the rule, protovalidate only the regex.
	if err := ValidateDir(config.Dir); err != nil {
		return err
	}
	if err := protovalidate.Validate(config); err != nil {
		return fmt.Errorf("invalid workspace source: %w", err)
	}
	u, err := url.Parse(config.Url)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.Contains(u.Hostname(), "*") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(config.Url, "\\\x00\r\n#") {
		return fmt.Errorf("workspace URL must be HTTPS without credentials, a query, or a fragment")
	}
	for part := range strings.SplitSeq(config.Ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") || strings.Contains(part, "..") {
			return fmt.Errorf("workspace ref must be a branch, tag, or full commit")
		}
	}
	return nil
}

// ParseSource decodes the sandbox guest's --workspace-source: a JSON object (one
// repository, the v1.1.1 form) or a JSON array of objects.
func ParseSource(raw []byte) ([]*configv1.GitWorkspaceConfig, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("decode workspace source: %w", err)
		}
		if len(items) > MaxRepositories {
			return nil, fmt.Errorf("workspace supports at most %d repositories", MaxRepositories)
		}
		configs := make([]*configv1.GitWorkspaceConfig, 0, len(items))
		for _, item := range items {
			config := &configv1.GitWorkspaceConfig{}
			if err := protojson.Unmarshal(item, config); err != nil {
				return nil, fmt.Errorf("decode workspace source: %w", err)
			}
			configs = append(configs, config)
		}
		return configs, nil
	}
	config := &configv1.GitWorkspaceConfig{}
	if err := protojson.Unmarshal(trimmed, config); err != nil {
		return nil, fmt.Errorf("decode workspace source: %w", err)
	}
	return []*configv1.GitWorkspaceConfig{config}, nil
}

// Dirs lists the workspace-relative directory of every repository ("" is the root).
func Dirs(configs []*configv1.GitWorkspaceConfig) []string {
	dirs := make([]string, 0, len(configs))
	for _, config := range configs {
		dirs = append(dirs, config.GetDir())
	}
	return dirs
}

// inputDigest identifies the configured sources. A single repository without
// dir keeps the v1.1.1 digest (the hash of its encoded message), so existing
// receipts stay valid across an upgrade.
func inputDigest(configs []*configv1.GitWorkspaceConfig) (string, error) {
	marshal := proto.MarshalOptions{Deterministic: true}
	hash := sha256.New()
	if len(configs) == 1 && configs[0].Dir == "" {
		raw, err := marshal.Marshal(configs[0])
		if err != nil {
			return "", fmt.Errorf("encode workspace input: %w", err)
		}
		hash.Write(raw)
		return hex.EncodeToString(hash.Sum(nil)), nil
	}
	for _, config := range configs {
		raw, err := marshal.Marshal(config)
		if err != nil {
			return "", fmt.Errorf("encode workspace input: %w", err)
		}
		fmt.Fprintf(hash, "%d:", len(raw))
		hash.Write(raw)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Initialize prepares a fresh workspace once. Completion is stored outside the
// checkout: later edits, commits, or removal of .git never cause a new fetch.
// The caller invokes this once during startup, before serving runtime traffic.
//
// Every repository is cloned, in order, into a private staging tree; only after
// ALL of them succeeded is the receipt written and the tree published as
// /data/workspace. A failure of any repository fails the whole preparation and
// leaves nothing published and nothing marked complete, so the caller's retry
// starts from an empty staging tree.
func Initialize(ctx context.Context, dataDir string, configs []*configv1.GitWorkspaceConfig) error {
	if len(configs) == 0 {
		return nil
	}
	if err := Validate(configs); err != nil {
		return err
	}
	if !filepath.IsAbs(dataDir) {
		return fmt.Errorf("workspace data directory must be absolute")
	}
	input, err := inputDigest(configs)
	if err != nil {
		return err
	}
	state := filepath.Join(dataDir, stateDirectory)
	if err := ensureDirectory(state); err != nil {
		return err
	}
	complete := filepath.Join(state, "complete.json")
	if _, err := readReceipt(complete, input); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	prepared := filepath.Join(state, "prepared.json")
	ctx, cancel := context.WithTimeout(ctx, StartupBudget(len(configs)))
	defer cancel()
	staging := filepath.Join(state, "staging")
	destination := Path(dataDir)
	if _, err := readReceipt(prepared, input); errors.Is(err, os.ErrNotExist) {
		if err := requireEmpty(destination); err != nil {
			return err
		}
		// This path is owned exclusively by unfinished initialization. Never
		// remove the published checkout when recovering a partial fetch.
		if err := os.RemoveAll(staging); err != nil {
			return fmt.Errorf("remove incomplete workspace staging: %w", err)
		}
		if err := os.Mkdir(staging, 0o755); err != nil {
			return fmt.Errorf("create workspace staging: %w", err)
		}
		repositories, err := checkoutAll(ctx, staging, configs)
		if err != nil {
			return err
		}
		data, err := json.Marshal(receipt{Version: 2, Input: input, Repositories: repositories})
		if err != nil {
			return fmt.Errorf("encode workspace receipt: %w", err)
		}
		if err := os.WriteFile(prepared+".tmp", data, 0o600); err != nil {
			return fmt.Errorf("write workspace receipt: %w", err)
		}
		if err := os.Rename(prepared+".tmp", prepared); err != nil {
			return fmt.Errorf("publish workspace receipt: %w", err)
		}
	} else if err != nil {
		return err
	}
	if info, err := os.Lstat(staging); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("workspace staging must be a directory, not a symlink")
		}
		if err := verifyPreparedCommit(ctx, staging, prepared, input); err != nil {
			return err
		}
		if err := requireEmpty(destination); err != nil {
			return err
		}
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove empty workspace directory: %w", err)
		}
		if err := os.Rename(staging, destination); err != nil {
			return fmt.Errorf("publish workspace checkout: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect workspace staging: %w", err)
	} else {
		// A crash may have interrupted completion after the directory rename.
		if err := verifyPreparedCommit(ctx, destination, prepared, input); err != nil {
			return err
		}
	}
	if err := os.Rename(prepared, complete); err != nil {
		return fmt.Errorf("finish workspace initialization: %w", err)
	}
	return nil
}

// checkoutAll clones the repositories in order, each under its own
// StartupTimeout, and returns what was resolved for the receipt.
func checkoutAll(ctx context.Context, root string, configs []*configv1.GitWorkspaceConfig) ([]receiptRepository, error) {
	repositories := make([]receiptRepository, 0, len(configs))
	for i, config := range configs {
		directory := filepath.Join(root, filepath.FromSlash(config.Dir))
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return nil, fmt.Errorf("create workspace repository %d directory: %w", i, err)
		}
		repositoryCtx, cancel := context.WithTimeout(ctx, StartupTimeout)
		commit, err := checkout(repositoryCtx, directory, config)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("prepare workspace repository %d (dir %q): %w", i, config.Dir, err)
		}
		repositories = append(repositories, receiptRepository{URL: config.Url, Ref: config.Ref, Commit: commit, Dir: config.Dir})
	}
	return repositories, nil
}

func verifyPreparedCommit(ctx context.Context, root, prepared, input string) error {
	saved, err := readReceipt(prepared, input)
	if err != nil {
		return err
	}
	for _, repository := range saved.Repositories {
		head, err := git(ctx, filepath.Join(root, filepath.FromSlash(repository.Dir)), "rev-parse", "HEAD")
		if err != nil {
			return fmt.Errorf("verify unfinished workspace: %w", err)
		}
		if strings.TrimSpace(string(head)) != repository.Commit {
			return fmt.Errorf("workspace does not match unfinished initialization")
		}
	}
	return nil
}

func ensureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("create workspace state directory: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect workspace state: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace state must be a directory, not a symlink")
	}
	return nil
}

func readReceipt(path, input string) (receipt, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return receipt{}, fmt.Errorf("inspect workspace receipt: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxReceiptBytes {
		return receipt{}, fmt.Errorf("workspace receipt must be a small regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return receipt{}, fmt.Errorf("read workspace receipt: %w", err)
	}
	var value receipt
	if err := json.Unmarshal(data, &value); err != nil {
		return receipt{}, fmt.Errorf("decode workspace receipt: %w", err)
	}
	conflict := fmt.Errorf("workspace receipt conflicts with the configured source")
	if value.Input != input {
		return receipt{}, conflict
	}
	switch value.Version {
	case 1:
		// v1.1.1: one repository at the workspace root.
		if !commitPattern.MatchString(value.Commit) || len(value.Repositories) != 0 {
			return receipt{}, conflict
		}
		value.Repositories = []receiptRepository{{Commit: value.Commit}}
	case 2:
		if value.Commit != "" || len(value.Repositories) == 0 || len(value.Repositories) > MaxRepositories {
			return receipt{}, conflict
		}
		for _, repository := range value.Repositories {
			if !commitPattern.MatchString(repository.Commit) || ValidateDir(repository.Dir) != nil {
				return receipt{}, conflict
			}
		}
	default:
		return receipt{}, conflict
	}
	return value, nil
}

func requireEmpty(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect workspace: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("uninitialized workspace must be an empty directory")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return fmt.Errorf("read workspace directory: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("refusing to replace a nonempty workspace without an initialization receipt")
	}
	return nil
}

func checkout(ctx context.Context, directory string, config *configv1.GitWorkspaceConfig) (string, error) {
	transport := []string{"-c", "http.followRedirects=false"}
	if config.Authorization {
		transport = append(transport, "-c", "http.extraHeader=Authorization: kagent-credential-injected")
	}
	// Advertised object IDs identify the format without downloading the default
	// branch. Initialize that format before fetching a SHA-1 or SHA-256 source.
	refs, err := git(ctx, directory, append(transport, "ls-remote", "--", config.Url)...)
	if err != nil {
		return "", fmt.Errorf("read workspace refs: %w", err)
	}
	format, err := advertisedObjectFormat(refs, config.Ref)
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, directory, "init", "--quiet", "--object-format="+format); err != nil {
		return "", fmt.Errorf("initialize workspace repository: %w", err)
	}
	if _, err := git(ctx, directory, "remote", "add", "origin", config.Url); err != nil {
		return "", fmt.Errorf("configure workspace remote: %w", err)
	}
	if _, err := git(ctx, directory, append(transport, "fetch", "--quiet", "--no-tags", "--depth=1", "origin", config.Ref)...); err != nil {
		return "", fmt.Errorf("fetch workspace ref: %w", err)
	}
	if _, err := git(ctx, directory, "checkout", "--quiet", "--detach", "FETCH_HEAD"); err != nil {
		return "", err
	}
	head, err := git(ctx, directory, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(head))
	if !commitPattern.MatchString(commit) {
		return "", fmt.Errorf("git returned an invalid workspace commit")
	}
	if commitPattern.MatchString(config.Ref) && config.Ref != commit {
		return "", fmt.Errorf("git returned a different commit than requested")
	}
	return commit, nil
}

func advertisedObjectFormat(refs []byte, ref string) (string, error) {
	objectID, _, ok := strings.Cut(string(refs), "\t")
	// Some servers allow fetching a full SHA without advertising any refs.
	// That SHA identifies the object format even when ls-remote is empty.
	if len(refs) == 0 {
		objectID, ok = strings.ToLower(ref), true
	}
	if !ok || !commitPattern.MatchString(objectID) {
		return "", fmt.Errorf("workspace repository did not advertise a supported Git object format")
	}
	if len(objectID) == 64 {
		return "sha256", nil
	}
	return "sha1", nil
}

func git(ctx context.Context, directory string, args ...string) ([]byte, error) {
	args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "credential.helper=", "-c", "init.templateDir=", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always"}, args...)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = directory
	// Inherit process plumbing and projected TLS trust, never caller-supplied
	// Git configuration, hooks, credential helpers, or repository overrides.
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.HasPrefix(name, "GIT_") || name == "GIT_SSL_CAINFO" || name == "GIT_SSL_CAPATH" {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_LFS_SKIP_SMUDGE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) {
			if diagnostic := gitDiagnostic(exitError.Stderr); diagnostic != "" {
				logging.FromContext(ctx).ErrorContext(ctx, "workspace Git command failed", "error", err, "stderr", diagnostic)
			}
		}
		return nil, fmt.Errorf("workspace Git command failed: %w", err)
	}
	return output, nil
}

// gitDiagnostic keeps a bounded tail of local Git diagnostics. Remote messages
// may echo gateway-injected credentials; URLs and authorization headers can also
// contain secrets. These details belong only in runtime logs, never public status.
func gitDiagnostic(stderr []byte) string {
	text := strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, string(stderr))
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lower := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(lower, "remote:") || strings.Contains(lower, "authorization:") {
			lines[i] = "[redacted]"
		}
	}
	text = diagnosticURLPattern.ReplaceAllString(strings.Join(lines, "\n"), "[redacted URL]")
	// Sanitize before truncating so a cut URL or header cannot evade redaction.
	const limit = 4096
	text = strings.ToValidUTF8(text[max(0, len(text)-limit):], "")
	return strings.TrimSpace(text)
}
