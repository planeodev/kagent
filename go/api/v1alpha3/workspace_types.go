// Copyright 2026 The kagent Authors
// SPDX-License-Identifier: Apache-2.0

package v1alpha3

import corev1 "k8s.io/api/core/v1"

// WorkspaceSpec selects the initial files captured in the prepared runtime.
// An empty object selects an empty workspace.
type WorkspaceSpec struct {
	// Repositories selects the Git repositories to check out during preparation.
	// One repository without a dir is checked out directly into /data/workspace.
	// With several repositories each one sets a dir and is checked out into
	// /data/workspace/<dir>; the dirs must be unique and none may contain
	// another. At most 8 repositories are supported. An empty list leaves the
	// workspace empty. The cap is workspace.MaxRepositories in go/pkg/workspace.
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=8
	// +kubebuilder:validation:XValidation:rule="self.size() <= 1 || self.all(r, has(r.dir))",message="dir is required on every repository when more than one repository is configured"
	// +kubebuilder:validation:XValidation:rule="self.all(a, !has(a.dir) || self.filter(b, has(b.dir) && b.dir == a.dir).size() == 1)",message="repository dirs must be unique"
	// +kubebuilder:validation:XValidation:rule="self.all(a, !has(a.dir) || self.all(b, !has(b.dir) || !b.dir.startsWith(a.dir + '/')))",message="a repository dir must not be inside another repository's dir"
	// +optional
	Repositories []GitWorkspaceSource `json:"repositories,omitempty"`
}

// GitWorkspaceSource prepares one repository. New instances reuse the prepared
// commit; resumes and forks preserve their saved files without fetching again.
// +kubebuilder:validation:AtMostOneOf=credentialRef;credentialProvider
type GitWorkspaceSource struct {
	// URL is an HTTPS repository URL without embedded credentials or a query.
	// +kubebuilder:validation:Pattern=`^https://[^[:space:]@?#]+$`
	// +kubebuilder:validation:MaxLength=2048
	// +required
	URL string `json:"url"`
	// Ref selects a full commit SHA (recommended), branch, or tag.
	// Branches and tags are resolved during preparation; moving them does not
	// update the prepared workspace automatically. Use a SHA for reproducibility.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._/-]*$`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	// +required
	Ref string `json:"ref"`
	// Dir is the relative path below /data/workspace that receives this
	// repository (for example "services/api"). Omit it for a single repository to
	// keep the v1.1.1 layout (the repository is the workspace root); it is required
	// on every repository when there is more than one. It must be a clean relative
	// path: no leading or trailing "/", no "." or ".." segment, no segment that
	// starts with ".", no backslash.
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`
	// +kubebuilder:validation:MaxLength=256
	// +optional
	Dir string `json:"dir,omitempty"`
	// CredentialRef selects a same-namespace Secret key containing the complete
	// Git HTTPS Authorization value. Only golden preparation receives this grant.
	// +kubebuilder:validation:XValidation:rule="has(self.name) && self.name != '' && self.key != '' && (!has(self.optional) || !self.optional)",message="credentialRef requires a Secret name and key and cannot be optional"
	// +optional
	CredentialRef *corev1.SecretKeySelector `json:"credentialRef,omitempty"`
	// CredentialProvider selects a credential of an external credential provider
	// that returns the complete Git HTTPS Authorization value. The provider
	// must be registered with the egress gateway. Only golden preparation receives this grant.
	// +optional
	CredentialProvider *EgressCredentialProvider `json:"credentialProvider,omitempty"`
}
