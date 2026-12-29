// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"strings"
	"testing"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
)

func TestConfigValidatesWorkspaceRepositories(t *testing.T) {
	source := func(dir string) *configv1.GitWorkspaceConfig {
		return &configv1.GitWorkspaceConfig{Url: "https://github.com/org/repo.git", Ref: "main", Dir: dir}
	}
	for _, test := range []struct {
		name      string
		workspace []*configv1.GitWorkspaceConfig
		wantError string
	}{
		{name: "none"},
		{name: "one at the root", workspace: []*configv1.GitWorkspaceConfig{source("")}},
		{name: "two with dirs", workspace: []*configv1.GitWorkspaceConfig{source("api"), source("web")}},
		{name: "two without dirs", workspace: []*configv1.GitWorkspaceConfig{source(""), source("")}, wantError: "dir is required"},
		{name: "overlap", workspace: []*configv1.GitWorkspaceConfig{source("a"), source("a/b")}, wantError: "inside the dir"},
		{name: "traversal", workspace: []*configv1.GitWorkspaceConfig{source("../x")}, wantError: "clean relative path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := Production("gpt-5.2-codex", "help")
			config.Provider = Provider{Name: "openai"}
			config.Workspace = test.workspace
			err := config.Validate()
			if test.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("Validate() error = %v, want %q", err, test.wantError)
			}
		})
	}
}

func TestConfigWorkspaceRoundTrip(t *testing.T) {
	config := Production("gpt-5.2-codex", "help")
	config.Provider = Provider{Name: "openai"}
	config.Workspace = []*configv1.GitWorkspaceConfig{
		{Url: "https://github.com/org/api.git", Ref: "main", Dir: "api", Authorization: true},
		{Url: "https://github.com/org/web.git", Ref: "v1", Dir: "web"},
	}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Workspace) != 2 || parsed.Workspace[0].Dir != "api" || !parsed.Workspace[0].Authorization || parsed.Workspace[1].Ref != "v1" {
		t.Fatalf("workspace = %v", parsed.Workspace)
	}
}
