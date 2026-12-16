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

// LlmGatewaySpec defines the desired state of LlmGateway.
type LlmGatewaySpec struct {
	ComponentSpec `json:",inline"`

	// MasterKeySecret holds the LiteLLM master key. The upstream chart
	// default is a development key.
	// +optional
	MasterKeySecret *SecretKeyRef `json:"masterKeySecret,omitempty"`
}

// LlmGatewayStatus defines the observed state of LlmGateway.
type LlmGatewayStatus struct {
	ComponentStatus `json:",inline"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// LlmGateway is the Schema for the llmgateways API.
type LlmGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   LlmGatewaySpec   `json:"spec,omitempty"`
	Status LlmGatewayStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// LlmGatewayList contains a list of LlmGateway.
type LlmGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LlmGateway `json:"items"`
}

func init() {
	SchemeBuilder.Register(&LlmGateway{}, &LlmGatewayList{})
}
