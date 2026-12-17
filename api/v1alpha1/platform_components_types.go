/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

// The components below have no component CR of their own, like the five
// that came before them. Enabled is a pointer so that nil means "follow the
// profile": a plain bool could not tell "left unset" from "switched off",
// and profile: complete has to be able to turn these on.

// OperatorSpec is the squad controller: the component that reconciles Squad
// and Agent CRs into agent workloads. It is not optional -- without it a
// platform installs but runs no agents.
type OperatorSpec struct {
	ComponentSpec `json:",inline"`
}

// BrowserServiceSpec runs the shared browser and its per-agent proxy. Off
// below the complete profile.
type BrowserServiceSpec struct {
	ComponentSpec `json:",inline"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// TerminalServiceSpec runs the terminal service and the step-ca that issues
// its certificates. step-ca has no lifecycle of its own, so it is reconciled
// as part of this component rather than named separately.
type TerminalServiceSpec struct {
	ComponentSpec `json:",inline"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// AgentEgressSpec runs the HTTP proxy that agent egress is forced through.
// Disabling it does not open egress: the default-deny NetworkPolicy stays
// either way, so agents simply lose their only route out.
type AgentEgressSpec struct {
	ComponentSpec `json:",inline"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// K8sMcpSpec runs the scoped Kubernetes/GitOps MCP server. Off by default at
// every profile: it is only useful with an explicit namespace scope and
// ArgoCD allowlist, and the server fails closed when those are empty.
type K8sMcpSpec struct {
	ComponentSpec `json:",inline"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Namespaces the server may act in. Empty means the server fails closed.
	// +optional
	Namespaces []string `json:"namespaces,omitempty"`

	// ArgoCDApps the server may act on. Empty means the server fails closed.
	// +optional
	ArgoCDApps []string `json:"argoCDApps,omitempty"`
}
