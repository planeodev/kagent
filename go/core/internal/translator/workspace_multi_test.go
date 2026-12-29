// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package translator_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"istio.io/istio/pkg/kube/krt"
	"istio.io/istio/pkg/kube/krt/krttest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
	"github.com/kagent-dev/kagent/go/api/v1alpha3"
	"github.com/kagent-dev/kagent/go/core/internal/egress"
	"github.com/kagent-dev/kagent/go/core/internal/substrate"
	"github.com/kagent-dev/kagent/go/core/internal/translator"
)

func secretRef(name string) *corev1.SecretKeySelector {
	return &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "authorization"}
}

func compileRepositories(t *testing.T, repositories ...v1alpha3.GitWorkspaceSource) ([]*configv1.GitWorkspaceConfig, egress.Access, error) {
	t.Helper()
	secrets := krttest.GetMockCollection[*corev1.Secret](krttest.NewMock(t, []any{
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "git", Namespace: "test"}, Data: map[string][]byte{"authorization": []byte("Bearer private-token")}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "test"}, Data: map[string][]byte{"authorization": []byte("Bearer other-token")}},
	}))
	return translator.CompileWorkspace(krt.TestingDummyContext{}, secrets, "test", &v1alpha3.WorkspaceSpec{Repositories: repositories})
}

func TestCompileWorkspaceMultipleRepositories(t *testing.T) {
	t.Run("keeps order, dirs and per-repository authorization", func(t *testing.T) {
		configs, access, err := compileRepositories(t,
			v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/api.git", Ref: "main", Dir: "services/api", CredentialRef: secretRef("git")},
			v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/web.git", Ref: "main", Dir: "services/web", CredentialRef: secretRef("git")},
			v1alpha3.GitWorkspaceSource{URL: "https://git.example.com/org/docs.git", Ref: "v1", Dir: "docs"},
		)
		require.NoError(t, err)
		require.Len(t, configs, 3)
		require.Equal(t, []string{"services/api", "services/web", "docs"}, []string{configs[0].Dir, configs[1].Dir, configs[2].Dir})
		require.Equal(t, []bool{true, true, false}, []bool{configs[0].Authorization, configs[1].Authorization, configs[2].Authorization})
		require.Equal(t, []string{"https://git.example.com:443", "https://github.com:443"}, access.Destinations, "egress stays per host")
		require.Len(t, access.Credentials, 1, "one credential per host and header")
		require.Equal(t, "https://github.com:443", access.Credentials[0].Origin)
	})
	t.Run("two repositories on one host with different credentials are refused", func(t *testing.T) {
		_, access, err := compileRepositories(t,
			v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/api.git", Ref: "main", Dir: "a", CredentialRef: secretRef("git")},
			v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/web.git", Ref: "main", Dir: "b", CredentialRef: secretRef("other")},
		)
		require.ErrorContains(t, err, "same credential")
		require.Empty(t, access.Credentials)
	})
	t.Run("the same URL twice needs different dirs", func(t *testing.T) {
		url := "https://github.com/org/api.git"
		configs, _, err := compileRepositories(t, v1alpha3.GitWorkspaceSource{URL: url, Ref: "main", Dir: "a"}, v1alpha3.GitWorkspaceSource{URL: url, Ref: "v1", Dir: "b"})
		require.NoError(t, err)
		require.Len(t, configs, 2)
		_, _, err = compileRepositories(t, v1alpha3.GitWorkspaceSource{URL: url, Ref: "main", Dir: "a"}, v1alpha3.GitWorkspaceSource{URL: url, Ref: "main", Dir: "a"})
		require.ErrorContains(t, err, "used by more than one repository")
	})
	for _, test := range []struct {
		name         string
		first, other string
		want         string
	}{
		{"missing dir", "a", "", "dir is required"},
		{"nested dir", "a", "a/b", `inside the dir "a"`},
		{"parent of an earlier dir", "a/b", "a", `inside the dir "a"`},
		{"absolute dir", "a", "/etc", "clean relative path"},
		{"parent traversal", "a", "../b", "clean relative path"},
		{"trailing slash", "a", "b/", "clean relative path"},
		{"backslash", "a", `b\c`, "clean relative path"},
		{"dot", "a", ".", "clean relative path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, access, err := compileRepositories(t,
				v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/api.git", Ref: "main", Dir: test.first},
				v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/web.git", Ref: "main", Dir: test.other},
			)
			require.ErrorContains(t, err, test.want)
			require.Empty(t, access.Destinations)
			var validation *translator.ValidationError
			require.ErrorAs(t, err, &validation)
		})
	}
	t.Run("keeps the URL and ref validation", func(t *testing.T) {
		for _, source := range []v1alpha3.GitWorkspaceSource{
			{URL: "https://token@github.com/org/api.git", Ref: "main", Dir: "b"},
			{URL: "ssh://git@github.com/org/api.git", Ref: "main", Dir: "b"},
			{URL: "https://github.com/org/api.git", Ref: "--upload-pack=evil", Dir: "b"},
		} {
			_, _, err := compileRepositories(t, v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/web.git", Ref: "main", Dir: "a"}, source)
			require.Error(t, err, source.URL+" "+source.Ref)
		}
	})
}

func TestMultiRepositoryRevisionIdentityAndWakeup(t *testing.T) {
	agent, template, harness, secret := workspaceInputs()
	agent.Spec.Workspace = &v1alpha3.WorkspaceSpec{Repositories: []v1alpha3.GitWorkspaceSource{
		{URL: "https://github.com/org/api.git", Ref: "main", Dir: "api", CredentialRef: secretRef("git")},
		{URL: "https://github.com/org/web.git", Ref: "main", Dir: "web", CredentialRef: secretRef("git")},
	}}
	compile := func() (*translator.RevisionID, *translator.CompileResult) {
		t.Helper()
		result, err := compiler(t, modelConfig(), template, harness, secret).CompileAgent(t.Context(), agent)
		require.NoError(t, err)
		id, err := result.Digest()
		require.NoError(t, err)
		return &id, result
	}
	original, result := compile()
	require.Equal(t, 2, result.WorkspaceRepositories)
	var compiled struct {
		Workspace []*configv1.GitWorkspaceConfig `json:"workspace"`
	}
	require.NoError(t, json.Unmarshal(result.ConfigJSON, &compiled))
	require.Len(t, compiled.Workspace, 2)
	require.Equal(t, "web", compiled.Workspace[1].Dir)
	bundle, err := result.BootstrapBundle(*original)
	require.NoError(t, err)
	actor, err := substrate.ActorTemplateForRevision(&result.Revision, *original, bundle, "")
	require.NoError(t, err)
	require.EqualValues(t, 2*180+60, actor.Containers[0].WakeupProbe.TimeoutSeconds, "each repository gets its own three-minute budget plus a minute for startup")

	for name, mutate := range map[string]func(){
		"dir":     func() { agent.Spec.Workspace.Repositories[1].Dir = "frontend" },
		"ref":     func() { agent.Spec.Workspace.Repositories[0].Ref = "0123456789abcdef0123456789abcdef01234567" },
		"url":     func() { agent.Spec.Workspace.Repositories[1].URL = "https://github.com/org/other.git" },
		"credRef": func() { agent.Spec.Workspace.Repositories[1].CredentialRef = nil },
		"order":   func() { r := agent.Spec.Workspace.Repositories; r[0], r[1] = r[1], r[0] },
		"added": func() {
			agent.Spec.Workspace.Repositories = append(agent.Spec.Workspace.Repositories, v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/c.git", Ref: "main", Dir: "c"})
		},
		"dropped": func() { agent.Spec.Workspace.Repositories = agent.Spec.Workspace.Repositories[:1] },
	} {
		t.Run("changing "+name+" changes the revision", func(t *testing.T) {
			before := agent.Spec.Workspace.DeepCopy()
			defer func() { agent.Spec.Workspace = before }()
			mutate()
			changed, _ := compile()
			require.NotEqual(t, *original, *changed)
		})
	}
}

func TestSandboxWorkspaceSourceEncoding(t *testing.T) {
	template := &v1alpha3.SandboxTemplate{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "scratch", UID: "uid"}, Spec: v1alpha3.SandboxTemplateSpec{
		Workload:  v1alpha3.SandboxTemplateWorkload{Image: "tools@sha256:" + strings.Repeat("a", 64)},
		Substrate: v1alpha3.RuntimeSubstratePolicy{WorkerPoolRef: v1alpha3.WorkerPoolReference{Name: "default"}, SnapshotPolicy: v1alpha3.RuntimeSnapshotPolicy{Location: "s3://snapshots/"}},
	}}
	policy := substrate.SandboxPolicy{GuestImage: "guest@sha256:" + strings.Repeat("b", 64), CPU: "1", Memory: "1Gi"}
	args := func(configs []*configv1.GitWorkspaceConfig, access egress.Access) (string, int32) {
		t.Helper()
		actor, _, _, err := substrate.SandboxActorTemplate(template, "", policy, configs, access)
		require.NoError(t, err)
		for _, arg := range actor.Containers[0].Args {
			if source, ok := strings.CutPrefix(arg, "--workspace-source="); ok {
				return source, actor.Containers[0].WakeupProbe.TimeoutSeconds
			}
		}
		return "", actor.Containers[0].WakeupProbe.TimeoutSeconds
	}
	one, access, err := compileRepositories(t, v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/api.git", Ref: "main"})
	require.NoError(t, err)
	source, timeout := args(one, access)
	// Byte-identical to v1.1.1: a JSON object, so existing sandbox revisions keep their identity.
	require.Equal(t, `{"url":"https://github.com/org/api.git","ref":"main"}`, source)
	require.EqualValues(t, 240, timeout)

	two, access, err := compileRepositories(t,
		v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/api.git", Ref: "main", Dir: "api"},
		v1alpha3.GitWorkspaceSource{URL: "https://github.com/org/web.git", Ref: "main", Dir: "web"})
	require.NoError(t, err)
	source, timeout = args(two, access)
	require.Equal(t, `[{"url":"https://github.com/org/api.git","ref":"main","dir":"api"},{"url":"https://github.com/org/web.git","ref":"main","dir":"web"}]`, source)
	require.EqualValues(t, 2*180+60, timeout)

	none, _ := args(nil, egress.Access{})
	require.Empty(t, none)
}
