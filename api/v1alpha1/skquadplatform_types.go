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

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	PhaseBase      = "Base"
	PhaseDatabase  = "Database"
	PhaseControl   = "ControlPlane"
	PhaseToolPlane = "ToolPlane"
	PhaseInterface = "Interface"
	PhaseExtras    = "Extras"
	PhaseReady     = "Ready"
)

// +kubebuilder:validation:Enum=Bundled;External
type DatabaseMode string

const (
	DatabaseBundled  DatabaseMode = "Bundled"
	DatabaseExternal DatabaseMode = "External"
)

// +kubebuilder:validation:Enum=minimal;standard
type Profile string

const (
	ProfileMinimal  Profile = "minimal"
	ProfileStandard Profile = "standard"
)

// +kubebuilder:validation:Enum=Auto;Required;Disabled
type NetworkPolicyMode string

const (
	NetworkPolicyAuto     NetworkPolicyMode = "Auto"
	NetworkPolicyRequired NetworkPolicyMode = "Required"
	NetworkPolicyDisabled NetworkPolicyMode = "Disabled"
)

// ConditionNetworkPolicyEnforced says whether the cluster blocks the traffic
// a NetworkPolicy forbids. False means skquad runs without network isolation.
const ConditionNetworkPolicyEnforced = "NetworkPolicyEnforced"

// ConditionToolGatewayLeftOut marks a minimal platform from before the tool
// gateway joined that profile. It keeps running without one.
const ConditionToolGatewayLeftOut = "ToolGatewayLeftOut"

type BundledDatabaseSpec struct {
	// +kubebuilder:default="10Gi"
	// +optional
	StorageSize resource.Quantity `json:"storageSize,omitempty"`

	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	// +optional
	ImageDigest string `json:"imageDigest,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.mode == 'External' ? has(self.external) : !has(self.external)",message="external is required when mode is External and must be absent when mode is Bundled"
// +kubebuilder:validation:XValidation:rule="self.mode == 'Bundled' || !has(self.bundled)",message="bundled may only be set when mode is Bundled"
type DatabaseSpec struct {
	// +kubebuilder:default=Bundled
	Mode DatabaseMode `json:"mode"`

	// +optional
	Bundled *BundledDatabaseSpec `json:"bundled,omitempty"`

	// +optional
	External *SecretKeyRef `json:"external,omitempty"`
}

type ComponentsSpec struct {
	// +optional
	ApiServer ApiServerSpec `json:"apiServer,omitempty"`

	// +optional
	LlmGateway LlmGatewaySpec `json:"llmGateway,omitempty"`

	// +optional
	ToolGateway ToolGatewaySpec `json:"toolGateway,omitempty"`

	// +optional
	WebConsole WebConsoleSpec `json:"webConsole,omitempty"`

	// +optional
	Embedder EmbedderSpec `json:"embedder,omitempty"`

	// +optional
	Operator OperatorSpec `json:"operator,omitempty"`

	// +optional
	BrowserService BrowserServiceSpec `json:"browserService,omitempty"`

	// +optional
	TerminalService TerminalServiceSpec `json:"terminalService,omitempty"`

	// +optional
	AgentEgress AgentEgressSpec `json:"agentEgress,omitempty"`

	// +optional
	K8sMcp K8sMcpSpec `json:"k8sMcp,omitempty"`
}

type OIDCSpec struct {
	// +kubebuilder:validation:MinLength=1
	Issuer string `json:"issuer"`

	// +kubebuilder:validation:MinLength=1
	Audience string `json:"audience"`

	// +optional
	AdminGroups []string `json:"adminGroups,omitempty"`

	// +optional
	ClientSecret *SecretKeyRef `json:"clientSecret,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="!self.enabled || (has(self.allowedCIDRs) && size(self.allowedCIDRs) > 0)",message="allowedCIDRs must list at least one network when break-glass is enabled"
// +kubebuilder:validation:XValidation:rule="!self.enabled || has(self.credentialsSecret)",message="credentialsSecret is required when break-glass is enabled"
type BreakGlassSpec struct {
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`

	// +kubebuilder:default=breakglass
	// +optional
	Username string `json:"username,omitempty"`

	// +kubebuilder:default="60m"
	// +optional
	TokenTTL string `json:"tokenTTL,omitempty"`

	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=5
	// +optional
	MaxAttempts int32 `json:"maxAttempts,omitempty"`

	// +kubebuilder:default="15m"
	// +optional
	Window string `json:"window,omitempty"`

	// +optional
	AllowedCIDRs []string `json:"allowedCIDRs,omitempty"`

	// +optional
	CredentialsSecret *SecretKeyRef `json:"credentialsSecret,omitempty"`
}

const (
	AuthModeOIDC  = "oidc"
	AuthModeToken = "token"
	AuthModeDev   = "dev"
)

type TokenAuthSpec struct {
	// +kubebuilder:default=skquad-console
	// +optional
	Audience string `json:"audience,omitempty"`

	// +optional
	AdditionalAdmins []string `json:"additionalAdmins,omitempty"`
}

type DevAuthSpec struct {
	// +kubebuilder:validation:Enum=true
	AcknowledgeInsecure bool `json:"acknowledgeInsecure"`

	// +kubebuilder:default=false
	// +optional
	AllowRemote bool `json:"allowRemote,omitempty"`
}

// +kubebuilder:validation:XValidation:rule="self.authMode != 'oidc' || has(self.oidc)",message="oidc is required when authMode is oidc"
// +kubebuilder:validation:XValidation:rule="self.authMode != 'dev' || (has(self.devAuth) && self.devAuth.acknowledgeInsecure)",message="authMode dev requires devAuth.acknowledgeInsecure: true, because it makes every caller a platform admin with no login"
// +kubebuilder:validation:XValidation:rule="self.authMode == 'dev' || !has(self.devAuth)",message="devAuth may only be set when authMode is dev"
// +kubebuilder:validation:XValidation:rule="self.authMode == 'token' || !has(self.tokenAuth)",message="tokenAuth may only be set when authMode is token"
// +kubebuilder:validation:XValidation:rule="self.authMode != 'oidc' || (has(self.oidc) && has(self.oidc.adminGroups) && size(self.oidc.adminGroups) > 0) || (has(self.breakGlass) && self.breakGlass.enabled)",message="oidc mode needs oidc.adminGroups, or break-glass enabled: with neither, every user lands as an ordinary user and nobody can administer the platform"
type SkquadPlatformSpec struct {
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// +kubebuilder:default="ghcr.io/skquad-ai"
	// +optional
	Registry string `json:"registry,omitempty"`

	// +kubebuilder:validation:Enum=oidc;token;dev
	// +kubebuilder:default=token
	AuthMode string `json:"authMode"`

	// +optional
	OIDC *OIDCSpec `json:"oidc,omitempty"`

	// +optional
	TokenAuth *TokenAuthSpec `json:"tokenAuth,omitempty"`

	// +optional
	DevAuth *DevAuthSpec `json:"devAuth,omitempty"`

	// +optional
	BreakGlass *BreakGlassSpec `json:"breakGlass,omitempty"`

	Database DatabaseSpec `json:"database"`

	// +kubebuilder:default=standard
	// +optional
	Profile Profile `json:"profile,omitempty"`

	// NetworkPolicy decides what happens on a cluster whose network plugin
	// does not enforce NetworkPolicy. Required waits: the tool gateway stays
	// unready until the policies work. Auto keeps the policies but stops
	// waiting for them once the tool gateway has shown for several minutes
	// that they have no effect, so skquad runs without isolation. Disabled
	// never creates them.
	// +kubebuilder:default=Required
	// +optional
	NetworkPolicy NetworkPolicyMode `json:"networkPolicy,omitempty"`

	// +optional
	Components ComponentsSpec `json:"components,omitempty"`
}

type ComponentState struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// +optional
	Ready bool `json:"ready,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

type SkquadPlatformStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// +optional
	Phase string `json:"phase,omitempty"`

	// +optional
	ComponentsReady string `json:"componentsReady,omitempty"`

	// +listType=map
	// +listMapKey=name
	// +optional
	Components []ComponentState `json:"components,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=skp
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Auth",type=string,JSONPath=`.spec.authMode`
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profile`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.componentsReady`
// +kubebuilder:printcolumn:name="Isolated",type=string,JSONPath=`.status.conditions[?(@.type=="NetworkPolicyEnforced")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

type SkquadPlatform struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SkquadPlatformSpec   `json:"spec,omitempty"`
	Status SkquadPlatformStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type SkquadPlatformList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SkquadPlatform `json:"items"`
}
