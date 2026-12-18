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

// EmbedderSpec defines the desired state of Embedder.
type EmbedderSpec struct {
	ComponentSpec `json:",inline"`

	// Enabled overrides the profile. nil follows it. Upstream publishes no
	// arm64 embedder image, so an arm64 cluster turns it off here rather
	// than dropping to the minimal profile.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// DevicePaths are host devices mounted for GPU inference, such as
	// /dev/dri or /dev/kfd. Empty means CPU only.
	// +optional
	DevicePaths []string `json:"devicePaths,omitempty"`
}
