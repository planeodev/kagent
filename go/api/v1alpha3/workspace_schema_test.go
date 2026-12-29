// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package v1alpha3

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	crdvalidation "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/validation"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	celvalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	schemavalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

// workspaceSchemaOf loads a shipped CRD, checks the apiserver would accept it
// (CEL compiles and stays inside the cost budget) and returns the schema of
// spec.workspace. It runs the apiserver's own schema and CEL validators without
// etcd, so it covers the rules even where envtest binaries are not installed.
func workspaceSchemaOf(t *testing.T, file string) (*apiextensions.JSONSchemaProps, *structuralschema.Structural) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(crdChartDir(t), file))
	require.NoError(t, err)
	var external apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.UnmarshalStrict(raw, &external))
	var crd apiextensions.CustomResourceDefinition
	require.NoError(t, apiextensionsv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(&external, &crd, nil))
	crd.Status = apiextensions.CustomResourceDefinitionStatus{StoredVersions: []string{"v1alpha3"}}
	if errs := crdvalidation.ValidateCustomResourceDefinition(t.Context(), &crd); len(errs) > 0 {
		t.Fatalf("the apiserver would reject %s: %v", file, errs)
	}
	var root *apiextensions.JSONSchemaProps
	if schema := crd.Spec.Versions[0].Schema; schema != nil {
		root = schema.OpenAPIV3Schema
	} else if crd.Spec.Validation != nil {
		root = crd.Spec.Validation.OpenAPIV3Schema
	}
	require.NotNil(t, root)
	workspace := root.Properties["spec"].Properties["workspace"]
	structural, err := structuralschema.NewStructural(root)
	require.NoError(t, err)
	spec := structural.Properties["spec"]
	workspaceStructural := spec.Properties["workspace"]
	return &workspace, &workspaceStructural
}

func TestWorkspaceSchemaAndCEL(t *testing.T) {
	repo := func(url, dir string) map[string]any {
		repository := map[string]any{"url": url, "ref": "main"}
		if dir != "" {
			repository["dir"] = dir
		}
		return repository
	}
	api, web := repo("https://github.com/org/api.git", "services/api"), repo("https://github.com/org/web.git", "services/web")
	many := func(n int) []any {
		var items []any
		for i := range n {
			items = append(items, repo("https://github.com/org/r.git", fmt.Sprintf("r%d", i)))
		}
		return items
	}
	for _, test := range []struct {
		name         string
		repositories []any
		wantError    string
	}{
		{"none", nil, ""},
		{"one without dir (the v1.1.1 form)", []any{repo("https://github.com/org/api.git", "")}, ""},
		{"one with dir", []any{api}, ""},
		{"two with dirs", []any{api, web}, ""},
		{"same URL twice, different dirs", []any{repo("https://github.com/org/api.git", "a"), repo("https://github.com/org/api.git", "b")}, ""},
		{"sibling name prefix is not nesting", []any{repo("https://github.com/org/a.git", "api"), repo("https://github.com/org/b.git", "api-gateway")}, ""},
		{"eight repositories", many(8), ""},
		{"nine repositories", many(9), "Too many"},
		{"two without dirs", []any{repo("https://github.com/org/a.git", ""), repo("https://github.com/org/b.git", "")}, "dir is required on every repository"},
		{"one of two without dir", []any{api, repo("https://github.com/org/b.git", "")}, "dir is required on every repository"},
		{"duplicate dir", []any{repo("https://github.com/org/a.git", "x"), repo("https://github.com/org/b.git", "x")}, "repository dirs must be unique"},
		{"duplicate dir, same URL", []any{repo("https://github.com/org/a.git", "x"), repo("https://github.com/org/a.git", "x")}, "repository dirs must be unique"},
		{"nested dir", []any{repo("https://github.com/org/a.git", "x"), repo("https://github.com/org/b.git", "x/y")}, "must not be inside another repository's dir"},
		{"nested dir, reversed", []any{repo("https://github.com/org/a.git", "x/y"), repo("https://github.com/org/b.git", "x")}, "must not be inside another repository's dir"},
		{"absolute dir", []any{repo("https://github.com/org/a.git", "/etc")}, "dir"},
		{"parent dir", []any{repo("https://github.com/org/a.git", "..")}, "dir"},
		{"parent inside", []any{repo("https://github.com/org/a.git", "a/../b")}, "dir"},
		{"dot dir", []any{repo("https://github.com/org/a.git", ".")}, "dir"},
		{"hidden dir", []any{repo("https://github.com/org/a.git", ".git")}, "dir"},
		{"trailing slash", []any{repo("https://github.com/org/a.git", "a/")}, "dir"},
		{"double slash", []any{repo("https://github.com/org/a.git", "a//b")}, "dir"},
		{"backslash", []any{repo("https://github.com/org/a.git", `a\b`)}, "dir"},
		{"credentials in the URL are still rejected", []any{repo("https://token@github.com/org/a.git", "a")}, "url"},
		{"ssh is still rejected", []any{repo("ssh://git@github.com/org/a.git", "a")}, "url"},
		{"option-like ref is still rejected", []any{map[string]any{"url": "https://github.com/org/a.git", "ref": "--evil", "dir": "a"}}, "ref"},
	} {
		for _, file := range []string{"api.kagent.dev_agents.yaml", "api.kagent.dev_sandboxtemplates.yaml"} {
			t.Run(file+"/"+test.name, func(t *testing.T) {
				props, structural := workspaceSchemaOf(t, file)
				workspace := map[string]any{"repositories": test.repositories}
				if test.repositories == nil {
					workspace = map[string]any{}
				}
				path := field.NewPath("spec", "workspace")
				validator, _, err := schemavalidation.NewSchemaValidator(props)
				require.NoError(t, err)
				errs := schemavalidation.ValidateCustomResource(path, workspace, validator)
				if len(errs) == 0 {
					celErrs, _ := celvalidation.NewValidator(structural, false, celconfig.PerCallLimit).Validate(t.Context(), path, structural, workspace, nil, celconfig.RuntimeCELCostBudget)
					errs = append(errs, celErrs...)
				}
				if test.wantError == "" {
					require.Empty(t, errs)
					return
				}
				require.NotEmpty(t, errs)
				require.True(t, strings.Contains(errs.ToAggregate().Error(), test.wantError), "%v does not contain %q", errs, test.wantError)
			})
		}
	}
}
