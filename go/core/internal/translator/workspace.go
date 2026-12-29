// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package translator

import (
	"fmt"
	"net/url"

	"istio.io/istio/pkg/kube/krt"
	corev1 "k8s.io/api/core/v1"

	configv1 "github.com/kagent-dev/kagent/go/api/gen/kagent/config/v1"
	"github.com/kagent-dev/kagent/go/api/v1alpha3"
	"github.com/kagent-dev/kagent/go/core/internal/egress"
	"github.com/kagent-dev/kagent/go/pkg/workspace"
)

// CompileWorkspace resolves the selected sources and their preparation-only
// access. Secret values never enter the compiled inputs. One repository without
// a dir compiles exactly as in v1.1.1; several repositories each carry a dir.
// Egress stays per host: the origins of all repositories are allowed together,
// and two repositories on one host must use the same credential.
func CompileWorkspace(ctx krt.HandlerContext, secrets krt.Collection[*corev1.Secret], namespace string, selected *v1alpha3.WorkspaceSpec) ([]*configv1.GitWorkspaceConfig, egress.Access, error) {
	if selected == nil || len(selected.Repositories) == 0 {
		return nil, egress.Access{}, nil
	}
	if len(selected.Repositories) > workspace.MaxRepositories {
		return nil, egress.Access{}, NewValidationError("workspace.repositories supports at most %d repositories", workspace.MaxRepositories)
	}
	configs := make([]*configv1.GitWorkspaceConfig, 0, len(selected.Repositories))
	var origins []string
	var credentials []egress.Credential
	for i, source := range selected.Repositories {
		if source.CredentialRef != nil && source.CredentialProvider != nil {
			return nil, egress.Access{}, NewValidationError("workspace.repositories[%d] allows at most one of credentialRef and credentialProvider", i)
		}
		config := &configv1.GitWorkspaceConfig{Url: source.URL, Ref: source.Ref, Dir: source.Dir, Authorization: source.CredentialRef != nil || source.CredentialProvider != nil}
		if err := workspace.ValidateSource(config); err != nil {
			return nil, egress.Access{}, NewValidationError("invalid workspace.repositories[%d]: %v", i, err)
		}
		configs = append(configs, config)
		u, err := url.Parse(config.Url)
		if err != nil {
			return nil, egress.Access{}, NewValidationError("invalid workspace.repositories[%d]: %v", i, err)
		}
		origin := egress.Origin(u)
		origins = append(origins, origin)
		if ref := source.CredentialRef; ref != nil {
			if ref.Name == "" || ref.Key == "" || (ref.Optional != nil && *ref.Optional) {
				return nil, egress.Access{}, NewValidationError("workspace.repositories[%d] credentialRef requires a Secret name and key and cannot be optional", i)
			}
			secret := krt.FetchOne(ctx, secrets, krt.FilterKey(namespace+"/"+ref.Name))
			if secret == nil || len((*secret).Data[ref.Key]) == 0 {
				return nil, egress.Access{}, fmt.Errorf("workspace credential Secret %s/%s key %q is missing or empty", namespace, ref.Name, ref.Key)
			}
			credentials = append(credentials, egress.Credential{Origin: origin, Header: "authorization", URI: secretURI(namespace, ref.Name, ref.Key)})
		}
		if provider := source.CredentialProvider; provider != nil {
			uri, err := egress.ProviderCredentialURI(provider.Name, namespace, provider.Path)
			if err != nil {
				return nil, egress.Access{}, NewValidationError("invalid workspace.repositories[%d] credentialProvider: %v", i, err)
			}
			credentials = append(credentials, egress.Credential{Origin: origin, Header: "authorization", URI: uri})
		}
	}
	if err := workspace.Validate(configs); err != nil {
		return nil, egress.Access{}, NewValidationError("invalid workspace: %v", err)
	}
	access, err := egress.CanonicalAccess(origins, credentials, nil)
	if err != nil {
		return nil, egress.Access{}, NewValidationError("invalid workspace access (repositories on one host must use the same credential): %v", err)
	}
	return configs, access, nil
}
