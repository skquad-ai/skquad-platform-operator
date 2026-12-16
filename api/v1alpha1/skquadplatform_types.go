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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// SkquadPlatformSpec defines the desired state of SkquadPlatform.
type SkquadPlatformSpec struct {
	// Version is the upstream skquad release this platform tracks.
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// Registry holding the component images.
	// +kubebuilder:default="ghcr.io/rossbrigoli"
	// +optional
	Registry string `json:"registry,omitempty"`

	// AuthMode for the control plane. Upstream also accepts "dev", which
	// makes every caller a platform admin and, with allowRemote, every pod
	// in the cluster one as well. It is deliberately not representable here.
	// +kubebuilder:validation:Enum=oidc;breakglass
	// +kubebuilder:default=oidc
	AuthMode string `json:"authMode"`

	// Database the control plane uses, referenced by Secret.
	// +optional
	Database *SecretKeyRef `json:"database,omitempty"`

	// InstallOrder is the sequence components are brought up in. Each waits
	// for the one before it to report Ready, which is the ordering upstream's
	// Helm chart does not give you.
	// +kubebuilder:default={"LlmGateway","ToolGateway","ApiServer","Embedder","WebConsole"}
	// +optional
	InstallOrder []string `json:"installOrder,omitempty"`

	// ComponentSelector picks up the component CRs this platform owns, the
	// way a Prometheus CR selects ServiceMonitors. Nil means components in
	// the platform's own namespace.
	// +optional
	ComponentSelector *metav1.LabelSelector `json:"componentSelector,omitempty"`
}

// SkquadPlatformStatus defines the observed state of SkquadPlatform.
type SkquadPlatformStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Phase names the component currently being reconciled.
	// +optional
	Phase string `json:"phase,omitempty"`

	// ComponentsReady reads "3/5".
	// +optional
	ComponentsReady string `json:"componentsReady,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.spec.version`
// +kubebuilder:printcolumn:name="Auth",type=string,JSONPath=`.spec.authMode`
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

func init() {
	SchemeBuilder.Register(&SkquadPlatform{}, &SkquadPlatformList{})
}
