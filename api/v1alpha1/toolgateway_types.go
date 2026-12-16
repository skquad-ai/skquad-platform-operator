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

// ToolGatewaySpec defines the desired state of ToolGateway.
type ToolGatewaySpec struct {
	ComponentSpec `json:",inline"`

	// InternalTokenSecret holds the token the API server presents to the
	// gateway's internal API.
	// +optional
	InternalTokenSecret *SecretKeyRef `json:"internalTokenSecret,omitempty"`

	// ClusterCIDRs are carved out of the gateway's public egress allowance.
	// Left empty on kind or minikube, the gateway never reaches Ready.
	// +optional
	ClusterCIDRs []string `json:"clusterCIDRs,omitempty"`
}

// ToolGatewayStatus defines the observed state of ToolGateway.
type ToolGatewayStatus struct {
	ComponentStatus `json:",inline"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// ToolGateway is the Schema for the toolgateways API.
type ToolGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ToolGatewaySpec   `json:"spec,omitempty"`
	Status ToolGatewayStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ToolGatewayList contains a list of ToolGateway.
type ToolGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ToolGateway `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ToolGateway{}, &ToolGatewayList{})
}
