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

// Install phases, in the order the reconciler runs them. Postgres must be
// ready before the api-server and llm-gateway, which both run migrations
// during startup and exit if the database is unreachable.
const (
	PhaseBase      = "Base"
	PhaseDatabase  = "Database"
	PhaseControl   = "ControlPlane"
	PhaseToolPlane = "ToolPlane"
	PhaseInterface = "Interface"
	PhaseExtras    = "Extras"
	PhaseReady     = "Ready"
)

// DatabaseMode selects where the control plane's Postgres comes from.
// +kubebuilder:validation:Enum=Bundled;External
type DatabaseMode string

const (
	// DatabaseBundled runs the pgvector StatefulSet this operator owns.
	DatabaseBundled DatabaseMode = "Bundled"
	// DatabaseExternal points at a Postgres someone else operates.
	DatabaseExternal DatabaseMode = "External"
)

// Profile selects which components a platform runs. Per-component Enabled
// overrides it.
// +kubebuilder:validation:Enum=minimal;standard
type Profile string

const (
	ProfileMinimal  Profile = "minimal"
	ProfileStandard Profile = "standard"
)

// BundledDatabaseSpec sizes the Postgres this operator runs. The image is
// pgvector, not stock Postgres: the control plane's memory search needs the
// vector extension.
type BundledDatabaseSpec struct {
	// +kubebuilder:default="10Gi"
	// +optional
	StorageSize resource.Quantity `json:"storageSize,omitempty"`

	// StorageClassName empty means the cluster default.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// +kubebuilder:validation:Pattern=`^sha256:[a-f0-9]{64}$`
	// +optional
	ImageDigest string `json:"imageDigest,omitempty"`
}

// DatabaseSpec is a discriminated union. It is required, and the CEL rule
// makes the unusable combinations unrepresentable rather than leaving them
// to fail at reconcile time: a platform with no database can never converge,
// because the api-server runs its migrations during construction.
// +kubebuilder:validation:XValidation:rule="self.mode == 'External' ? has(self.external) : !has(self.external)",message="external is required when mode is External and must be absent when mode is Bundled"
// +kubebuilder:validation:XValidation:rule="self.mode == 'Bundled' || !has(self.bundled)",message="bundled may only be set when mode is Bundled"
type DatabaseSpec struct {
	// +kubebuilder:default=Bundled
	Mode DatabaseMode `json:"mode"`

	// +optional
	Bundled *BundledDatabaseSpec `json:"bundled,omitempty"`

	// External names the Secret holding the connection URL.
	// +optional
	External *SecretKeyRef `json:"external,omitempty"`
}

// ComponentsSpec holds every component's sizing and placement. Components
// are defined here rather than as CRs of their own: nobody applies an
// api-server independently of the platform it belongs to. The CRs users do
// author on their own -- Squad and Agent -- stay separate, upstream.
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

// OIDCSpec is the identity provider the control plane trusts. Required
// whenever AuthMode is oidc: the api-server exits at startup when either
// value is missing.
//
// The issuer is resolved over the network during startup (OIDC discovery),
// so it has to be reachable from inside the cluster. An air-gapped install
// needs an issuer inside the air gap.
type OIDCSpec struct {
	// +kubebuilder:validation:MinLength=1
	Issuer string `json:"issuer"`

	// +kubebuilder:validation:MinLength=1
	Audience string `json:"audience"`

	// AdminGroups are the IdP group claims that map to platform_admin.
	// Without one, every authenticated user lands as an ordinary user and
	// nobody can administer the platform -- it comes up and is unusable.
	// +optional
	AdminGroups []string `json:"adminGroups,omitempty"`

	// ClientSecret holds the web console's OIDC client credentials.
	// +optional
	ClientSecret *SecretKeyRef `json:"clientSecret,omitempty"`
}

// BreakGlassSpec is the emergency login path. It is not an auth mode: it
// runs alongside OIDC, and the control plane toggles it independently.
// Enabling it with no allowedCIDRs is refused rather than defaulted,
// because the default that suggests itself is "from anywhere".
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

	// AllowedCIDRs are the source networks that may use break-glass.
	// +optional
	AllowedCIDRs []string `json:"allowedCIDRs,omitempty"`

	// CredentialsSecret holds the password hash and the JWT signing key.
	// +optional
	CredentialsSecret *SecretKeyRef `json:"credentialsSecret,omitempty"`
}

// The authentication modes the control plane accepts.
const (
	AuthModeOIDC  = "oidc"
	AuthModeToken = "token"
	AuthModeDev   = "dev"
)

// TokenAuthSpec tunes token mode (upstream ADR-0032). Every field has a
// serviceable default, which is what lets a platform with no identity
// provider be valid with no auth configuration at all: the operator creates
// the ServiceAccount "<name>-admin" with no RBAC, and whoever may run
// `kubectl create token` against it signs in as platform admin.
type TokenAuthSpec struct {
	// Audience a sign-in token must carry
	// (`kubectl create token --audience=...`).
	// +kubebuilder:default=skquad-console
	// +optional
	Audience string `json:"audience,omitempty"`

	// AdditionalAdmins are further ServiceAccounts admitted as platform
	// admin, each written in full as system:serviceaccount:<namespace>:<name>.
	// +optional
	AdditionalAdmins []string `json:"additionalAdmins,omitempty"`
}

// DevAuthSpec turns off authentication. It exists so a local cluster with
// no identity provider can run the platform at all; it is not a mode to
// deploy.
type DevAuthSpec struct {
	// AcknowledgeInsecure must be set for dev mode to be accepted. There is
	// no default and no way to get dev mode without writing it: the field
	// is the whole point, making "every caller is a platform admin" a thing
	// someone typed rather than a thing they inherited.
	// +kubebuilder:validation:Enum=true
	AcknowledgeInsecure bool `json:"acknowledgeInsecure"`

	// AllowRemote serves callers that are not on loopback. Without it, dev
	// mode answers only `kubectl port-forward`, which keeps the blast
	// radius at whoever can already reach the API. With it, every pod in
	// the cluster -- agent pods included -- becomes a platform admin by
	// sending no credentials at all.
	// +kubebuilder:default=false
	// +optional
	AllowRemote bool `json:"allowRemote,omitempty"`
}

// SkquadPlatformSpec defines the desired state of SkquadPlatform.
// +kubebuilder:validation:XValidation:rule="self.authMode != 'oidc' || has(self.oidc)",message="oidc is required when authMode is oidc"
// +kubebuilder:validation:XValidation:rule="self.authMode != 'dev' || (has(self.devAuth) && self.devAuth.acknowledgeInsecure)",message="authMode dev requires devAuth.acknowledgeInsecure: true, because it makes every caller a platform admin with no login"
// +kubebuilder:validation:XValidation:rule="self.authMode == 'dev' || !has(self.devAuth)",message="devAuth may only be set when authMode is dev"
// +kubebuilder:validation:XValidation:rule="self.authMode == 'token' || !has(self.tokenAuth)",message="tokenAuth may only be set when authMode is token"
// +kubebuilder:validation:XValidation:rule="self.authMode != 'oidc' || (has(self.oidc) && has(self.oidc.adminGroups) && size(self.oidc.adminGroups) > 0) || (has(self.breakGlass) && self.breakGlass.enabled)",message="oidc mode needs oidc.adminGroups, or break-glass enabled: with neither, every user lands as an ordinary user and nobody can administer the platform"
type SkquadPlatformSpec struct {
	// Version is the upstream skquad release this platform tracks.
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// Registry holding the component images.
	// +kubebuilder:default="ghcr.io/skquad-ai"
	// +optional
	Registry string `json:"registry,omitempty"`

	// AuthMode for the control plane. "oidc" validates bearer tokens from
	// the configured issuer and is the mode for a deployment with an
	// identity provider. "token" (the default) signs people in with a
	// Kubernetes ServiceAccount token minted by `kubectl create token`: no
	// identity provider needed, and needs upstream 0.2.715 or later. "dev"
	// turns authentication off entirely and is reachable only by also
	// writing devAuth.acknowledgeInsecure.
	// +kubebuilder:validation:Enum=oidc;token;dev
	// +kubebuilder:default=token
	AuthMode string `json:"authMode"`

	// OIDC is the identity provider the control plane trusts.
	// +optional
	OIDC *OIDCSpec `json:"oidc,omitempty"`

	// TokenAuth is only read when AuthMode is token. Token mode works with
	// this left out entirely.
	// +optional
	TokenAuth *TokenAuthSpec `json:"tokenAuth,omitempty"`

	// DevAuth is only read when AuthMode is dev.
	// +optional
	DevAuth *DevAuthSpec `json:"devAuth,omitempty"`

	// BreakGlass is the emergency login path, off unless asked for. It is
	// orthogonal to AuthMode, not an alternative to it.
	// +optional
	BreakGlass *BreakGlassSpec `json:"breakGlass,omitempty"`

	// Database the control plane uses.
	Database DatabaseSpec `json:"database"`

	// Profile selects the component set. minimal is the control plane and
	// its gateways; standard adds the console and embedder. The browser,
	// terminal and egress components are in no profile: each is turned on
	// by its own components switch when it is wanted.
	// +kubebuilder:default=standard
	// +optional
	Profile Profile `json:"profile,omitempty"`

	// +optional
	Components ComponentsSpec `json:"components,omitempty"`
}

// ComponentState is one component's observed state, reported here because
// components have no CR of their own to carry status.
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

// SkquadPlatformStatus defines the observed state of SkquadPlatform.
type SkquadPlatformStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Phase names the install phase currently being reconciled.
	// +optional
	Phase string `json:"phase,omitempty"`

	// ComponentsReady reads "3/5".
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
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// SkquadPlatform is the Schema for the skquadplatforms API.
type SkquadPlatform struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SkquadPlatformSpec   `json:"spec,omitempty"`
	Status SkquadPlatformStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SkquadPlatformList contains a list of SkquadPlatform.
type SkquadPlatformList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SkquadPlatform `json:"items"`
}
