// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
)

// repositories starts n real smart-HTTPS Git servers and trusts all of them.
// Each repository is returned as a config with the given dirs.
func repositories(t *testing.T, dirs ...string) ([]*configv1.GitWorkspaceConfig, []repositoryFixture) {
	t.Helper()
	var fixtures []repositoryFixture
	var bundle []byte
	var configs []*configv1.GitWorkspaceConfig
	for _, dir := range dirs {
		fixture := repository(t, false, "sha1")
		pem, err := os.ReadFile(filepath.Join(fixture.root, "ca.pem"))
		require.NoError(t, err)
		bundle = append(bundle, pem...)
		fixture.config.Dir = dir
		fixtures = append(fixtures, fixture)
		configs = append(configs, fixture.config)
	}
	path := filepath.Join(t.TempDir(), "ca-bundle.pem")
	require.NoError(t, os.WriteFile(path, bundle, 0o600))
	t.Setenv("GIT_SSL_CAINFO", path)
	return configs, fixtures
}

func readComplete(t *testing.T, root string) receipt {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, stateDirectory, "complete.json"))
	require.NoError(t, err)
	var value receipt
	require.NoError(t, json.Unmarshal(data, &value))
	return value
}

func TestStartupBudget(t *testing.T) {
	require.Equal(t, StartupTimeout, StartupBudget(0), "never below one repository")
	require.Equal(t, StartupTimeout, StartupBudget(1), "one repository keeps the v1.1.1 budget")
	require.Equal(t, 3*StartupTimeout, StartupBudget(3))
	require.Equal(t, MaxRepositories*int(StartupTimeout), int(StartupBudget(MaxRepositories)))
}

func TestValidateRepositories(t *testing.T) {
	source := func(dir string) *configv1.GitWorkspaceConfig {
		return &configv1.GitWorkspaceConfig{Url: "https://github.com/org/repo.git", Ref: "main", Dir: dir}
	}
	many := func(n int) []*configv1.GitWorkspaceConfig {
		var configs []*configv1.GitWorkspaceConfig
		for i := range n {
			configs = append(configs, source(fmt.Sprintf("r%d", i)))
		}
		return configs
	}
	for _, test := range []struct {
		name    string
		configs []*configv1.GitWorkspaceConfig
		want    string
	}{
		{"none", nil, ""},
		{"single-without-dir", []*configv1.GitWorkspaceConfig{source("")}, ""},
		{"single-with-dir", []*configv1.GitWorkspaceConfig{source("services/api")}, ""},
		{"two-dirs", []*configv1.GitWorkspaceConfig{source("a"), source("b")}, ""},
		{"same-url-different-dirs", []*configv1.GitWorkspaceConfig{source("a"), source("b/c")}, ""},
		{"sibling-prefix-is-not-overlap", []*configv1.GitWorkspaceConfig{source("api"), source("api-gateway")}, ""},
		{"cap", many(MaxRepositories), ""},
		{"over-cap", many(MaxRepositories + 1), "at most 8 repositories"},
		{"two-without-dir", []*configv1.GitWorkspaceConfig{source(""), source("")}, "repositories[0].dir is required"},
		{"second-without-dir", []*configv1.GitWorkspaceConfig{source("a"), source("")}, "repositories[1].dir is required"},
		{"duplicate", []*configv1.GitWorkspaceConfig{source("a"), source("a")}, `"a" is used by more than one repository`},
		{"nested", []*configv1.GitWorkspaceConfig{source("a"), source("a/b")}, `"a/b" is inside the dir "a"`},
		{"nested-reversed", []*configv1.GitWorkspaceConfig{source("a/b"), source("a")}, `"a/b" is inside the dir "a"`},
		{"absolute", []*configv1.GitWorkspaceConfig{source("/etc")}, "clean relative path"},
		{"dot-dot", []*configv1.GitWorkspaceConfig{source("../x")}, "clean relative path"},
		{"dot-dot-inside", []*configv1.GitWorkspaceConfig{source("a/../b")}, "clean relative path"},
		{"dot", []*configv1.GitWorkspaceConfig{source(".")}, "clean relative path"},
		{"trailing-slash", []*configv1.GitWorkspaceConfig{source("a/")}, "clean relative path"},
		{"double-slash", []*configv1.GitWorkspaceConfig{source("a//b")}, "clean relative path"},
		{"backslash", []*configv1.GitWorkspaceConfig{source(`a\b`)}, "clean relative path"},
		{"hidden", []*configv1.GitWorkspaceConfig{source(".git")}, "clean relative path"},
		{"credential-url-still-rejected", []*configv1.GitWorkspaceConfig{{Url: "https://token@github.com/org/repo.git", Ref: "main", Dir: "a"}, source("b")}, "workspace URL"},
		{"option-ref-still-rejected", []*configv1.GitWorkspaceConfig{{Url: "https://github.com/org/repo.git", Ref: "--evil", Dir: "a"}, source("b")}, "invalid workspace source"},
		{"nil-entry", []*configv1.GitWorkspaceConfig{nil}, "is empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := Validate(test.configs)
			if test.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestInitializeMultipleRepositories(t *testing.T) {
	configs, fixtures := repositories(t, "services/api", "libs/shared", "docs")
	root := t.TempDir()
	require.NoError(t, Initialize(t.Context(), root, configs))
	for i, fixture := range fixtures {
		directory := filepath.Join(Path(root), configs[i].Dir)
		require.Equal(t, fixture.commit, runGit(t, directory, "rev-parse", "HEAD"))
		require.FileExists(t, filepath.Join(directory, "AGENTS.md"))
	}
	require.NoDirExists(t, filepath.Join(Path(root), ".git"), "repositories are subdirectories, the root is not a repository")
	require.NoFileExists(t, filepath.Join(root, stateDirectory, "prepared.json"))
	require.NoDirExists(t, filepath.Join(root, stateDirectory, "staging"))

	// The receipt records every repository: url, ref, resolved commit and dir.
	got := readComplete(t, root)
	require.Equal(t, 2, got.Version)
	require.Empty(t, got.Commit)
	require.Len(t, got.Repositories, 3)
	for i, fixture := range fixtures {
		require.Equal(t, receiptRepository{URL: fixture.config.Url, Ref: "main", Commit: fixture.commit, Dir: configs[i].Dir}, got.Repositories[i])
	}
	raw, err := os.ReadFile(filepath.Join(root, stateDirectory, "complete.json"))
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(raw)), "authorization")

	// A restore never contacts the sources again.
	before := make([]int32, len(fixtures))
	for i, fixture := range fixtures {
		before[i] = fixture.requests.Load()
		require.Positive(t, before[i])
		fixture.server.Close()
	}
	require.NoError(t, Initialize(t.Context(), root, configs))
	for i, fixture := range fixtures {
		require.Equal(t, before[i], fixture.requests.Load())
	}
}

func TestInitializeSameURLTwiceInDifferentDirs(t *testing.T) {
	configs, _ := repositories(t, "one")
	second := proto.Clone(configs[0]).(*configv1.GitWorkspaceConfig)
	second.Dir = "two"
	configs = append(configs, second)
	root := t.TempDir()
	require.NoError(t, Initialize(t.Context(), root, configs))
	require.Equal(t, runGit(t, filepath.Join(Path(root), "one"), "rev-parse", "HEAD"), runGit(t, filepath.Join(Path(root), "two"), "rev-parse", "HEAD"))
}

func TestInitializeSingleRepositoryWithDir(t *testing.T) {
	configs, fixtures := repositories(t, "app")
	root := t.TempDir()
	require.NoError(t, Initialize(t.Context(), root, configs))
	require.Equal(t, fixtures[0].commit, runGit(t, filepath.Join(Path(root), "app"), "rev-parse", "HEAD"))
	require.NoDirExists(t, filepath.Join(Path(root), ".git"))
}

func TestInitializePartialFailureIsAtomicAndRetryable(t *testing.T) {
	configs, fixtures := repositories(t, "first", "second", "third")
	root := t.TempDir()
	good := configs[1].Ref
	configs[1].Ref = "missing-branch"
	err := Initialize(t.Context(), root, configs)
	require.ErrorContains(t, err, `prepare workspace repository 1 (dir "second")`)
	// The first repository was cloned, in order, before the failure ...
	require.Positive(t, fixtures[0].requests.Load())
	// ... the third was never attempted ...
	require.Zero(t, fixtures[2].requests.Load())
	// ... and nothing is published or marked complete.
	require.NoDirExists(t, Path(root))
	require.NoFileExists(t, filepath.Join(root, stateDirectory, "complete.json"))
	require.NoFileExists(t, filepath.Join(root, stateDirectory, "prepared.json"))

	// The retry (the controller's existing path) starts clean and succeeds.
	configs[1].Ref = good
	require.NoError(t, Initialize(t.Context(), root, configs))
	for i, fixture := range fixtures {
		require.Equal(t, fixture.commit, runGit(t, filepath.Join(Path(root), configs[i].Dir), "rev-parse", "HEAD"))
	}
	require.Len(t, readComplete(t, root).Repositories, 3)
}

func TestInitializeMultipleRecoversPublication(t *testing.T) {
	for _, phase := range []string{"staged", "published"} {
		t.Run(phase, func(t *testing.T) {
			configs, fixtures := repositories(t, "a", "b")
			root := t.TempDir()
			require.NoError(t, Initialize(t.Context(), root, configs))
			for _, fixture := range fixtures {
				fixture.server.Close()
			}
			state := filepath.Join(root, stateDirectory)
			require.NoError(t, os.Rename(filepath.Join(state, "complete.json"), filepath.Join(state, "prepared.json")))
			if phase == "staged" {
				require.NoError(t, os.Rename(Path(root), filepath.Join(state, "staging")))
			}
			require.NoError(t, Initialize(t.Context(), root, configs))
			require.FileExists(t, filepath.Join(state, "complete.json"))
			require.Equal(t, fixtures[1].commit, runGit(t, filepath.Join(Path(root), "b"), "rev-parse", "HEAD"))
		})
	}
	t.Run("corrupt-second-repository", func(t *testing.T) {
		configs, _ := repositories(t, "a", "b")
		root := t.TempDir()
		require.NoError(t, Initialize(t.Context(), root, configs))
		state := filepath.Join(root, stateDirectory)
		require.NoError(t, os.Rename(filepath.Join(state, "complete.json"), filepath.Join(state, "prepared.json")))
		require.NoError(t, os.Rename(Path(root), filepath.Join(state, "staging")))
		runGit(t, filepath.Join(state, "staging", "b"), "commit", "-s", "--allow-empty", "-m", "unexpected change")
		require.ErrorContains(t, Initialize(t.Context(), root, configs), "does not match unfinished initialization")
		require.NoFileExists(t, filepath.Join(state, "complete.json"))
	})
}

func TestChangedRepositorySetIsADifferentInput(t *testing.T) {
	configs, _ := repositories(t, "a", "b")
	original, err := inputDigest(configs)
	require.NoError(t, err)
	for name, mutate := range map[string]func([]*configv1.GitWorkspaceConfig) []*configv1.GitWorkspaceConfig{
		"dir": func(c []*configv1.GitWorkspaceConfig) []*configv1.GitWorkspaceConfig { c[1].Dir = "c"; return c },
		"ref": func(c []*configv1.GitWorkspaceConfig) []*configv1.GitWorkspaceConfig { c[0].Ref = "other"; return c },
		"order": func(c []*configv1.GitWorkspaceConfig) []*configv1.GitWorkspaceConfig {
			c[0], c[1] = c[1], c[0]
			return c
		},
		"dropped": func(c []*configv1.GitWorkspaceConfig) []*configv1.GitWorkspaceConfig { return c[:1] },
	} {
		cloned := make([]*configv1.GitWorkspaceConfig, len(configs))
		for i, c := range configs {
			cloned[i] = proto.Clone(c).(*configv1.GitWorkspaceConfig)
		}
		changed, err := inputDigest(mutate(cloned))
		require.NoError(t, err)
		require.NotEqual(t, original, changed, name)
	}
}

// A workspace prepared by kagent v1.1.1 (receipt version 1, one repository at the
// root) must not be fetched again by this version.
func TestVersionOneReceiptIsHonored(t *testing.T) {
	fixture := repository(t, false, "sha1")
	root := t.TempDir()
	input, err := inputDigest(one(fixture.config))
	require.NoError(t, err)
	state := filepath.Join(root, stateDirectory)
	require.NoError(t, os.MkdirAll(state, 0o700))
	legacy, err := json.Marshal(map[string]any{"version": 1, "input": input, "commit": fixture.commit})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(state, "complete.json"), legacy, 0o600))
	fixture.server.Close()
	require.NoError(t, Initialize(t.Context(), root, one(fixture.config)))
	require.NoDirExists(t, Path(root))

	// The single-repository digest is the v1.1.1 one: the hash of the encoded message.
	require.Len(t, input, 64)
}

func TestSingleRepositoryReceiptRecordsEmptyDir(t *testing.T) {
	fixture := repository(t, false, "sha1")
	root := t.TempDir()
	require.NoError(t, Initialize(t.Context(), root, one(fixture.config)))
	got := readComplete(t, root)
	require.Equal(t, []receiptRepository{{URL: fixture.config.Url, Ref: "main", Commit: fixture.commit}}, got.Repositories)
	require.Equal(t, fixture.commit, runGit(t, Path(root), "rev-parse", "HEAD"), "one repository without dir is the workspace root")
}

func TestParseSource(t *testing.T) {
	single, err := ParseSource([]byte(`{"url":"https://github.com/o/r.git","ref":"main"}`))
	require.NoError(t, err)
	require.Len(t, single, 1)
	require.Equal(t, "main", single[0].Ref)
	many, err := ParseSource([]byte(` [{"url":"https://github.com/o/a.git","ref":"main","dir":"a"},{"url":"https://github.com/o/b.git","ref":"v1","dir":"b"}]`))
	require.NoError(t, err)
	require.Len(t, many, 2)
	require.Equal(t, "b", many[1].Dir)
	require.NoError(t, Validate(many))
	_, err = ParseSource([]byte(`[{"url":1}]`))
	require.Error(t, err)
	_, err = ParseSource([]byte(`[` + strings.Repeat(`{},`, MaxRepositories) + `{}]`))
	require.ErrorContains(t, err, "at most 8")
}
