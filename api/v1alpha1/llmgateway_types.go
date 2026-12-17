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

// LlmGatewaySpec defines the desired state of LlmGateway.
type LlmGatewaySpec struct {
	ComponentSpec `json:",inline"`

	// MasterKeySecret holds the LiteLLM master key. The upstream chart
	// default is a development key.
	// +optional
	MasterKeySecret *SecretKeyRef `json:"masterKeySecret,omitempty"`
}
