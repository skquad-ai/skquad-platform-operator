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

// BrowserServiceSpec runs the quarantined shared browser, whose only route
// out is the shared HTTP proxy.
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

	// SSHEgressNetworks are the networks terminal sessions may SSH into,
	// as CIDRs. Empty means the service reaches no SSH target at all.
	// +optional
	SSHEgressNetworks []string `json:"sshEgressNetworks,omitempty"`

	// Recording names the S3-compatible store session recordings stream to.
	// Unset, sessions are not recorded: the service refuses to start with a
	// store named but no credentials, so recording stays off until both are
	// in place.
	// +optional
	Recording TerminalRecordingSpec `json:"recording,omitempty"`
}

// TerminalRecordingSpec points the terminal service at an S3-compatible
// store. The credentials live in a Secret the operator creates empty in the
// terminal namespace; fill in its access-key and secret-key after install.
type TerminalRecordingSpec struct {
	// Endpoint of the store, e.g. http://minio.minio.svc.cluster.local:9000.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// Namespace the store runs in, for the egress NetworkPolicy.
	// +kubebuilder:default=minio
	// +optional
	Namespace string `json:"namespace,omitempty"`

	// Port the store listens on, for the egress NetworkPolicy.
	// +kubebuilder:default=9000
	// +optional
	Port int32 `json:"port,omitempty"`

	// +kubebuilder:default=skquad-terminal-recordings
	// +optional
	Bucket string `json:"bucket,omitempty"`
}

// AgentEgressSpec routes agent egress through the shared HTTP proxy, which
// identifies each caller by its pod IP. That is only safe on a CNI that
// stops pods from forging source addresses, which upstream's spoof drill
// (scripts/security-drills/egress_spoof_drill.sh) proves on a live cluster.
// The standard profile turns this on only once spoofDrillPassedOn records
// that the drill passed here. Disabling it does not open egress: the
// default-deny NetworkPolicy stays either way, so agents simply lose their
// only route out.
// +kubebuilder:validation:XValidation:rule="!has(self.enabled) || !self.enabled || has(self.spoofDrillPassedOn)",message="agent egress needs spoofDrillPassedOn: the proxy trusts caller pod IPs, so run upstream's egress spoof drill on this cluster first and record the date it passed"
type AgentEgressSpec struct {
	ComponentSpec `json:",inline"`

	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// +kubebuilder:validation:Pattern=`^\d{4}-\d{2}-\d{2}$`
	// +optional
	SpoofDrillPassedOn string `json:"spoofDrillPassedOn,omitempty"`
}

// K8sMcpSpec runs the scoped Kubernetes/GitOps MCP server. The server fails
// closed when its scope is empty, so the standard profile installs it only
// once namespaces or argoCDApps names what agents may touch.
// +kubebuilder:validation:XValidation:rule="!has(self.enabled) || !self.enabled || (has(self.namespaces) && size(self.namespaces) > 0) || (has(self.argoCDApps) && size(self.argoCDApps) > 0)",message="k8s-mcp needs a scope: list the namespaces or argoCDApps agents may act on, or the server refuses every request"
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

	// +kubebuilder:default=argocd
	// +optional
	ArgoCDNamespace string `json:"argoCDNamespace,omitempty"`
}
