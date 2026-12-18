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

// WebConsoleSpec defines the desired state of WebConsole.
type WebConsoleSpec struct {
	ComponentSpec `json:",inline"`

	// Enabled overrides the profile. nil follows it.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// PublicBaseURL is the origin a browser reaches the console on. The
	// console runs server-side rendering behind a proxy, so without it
	// Next.js builds redirects from its own bind address and sends people
	// to localhost.
	// +optional
	PublicBaseURL string `json:"publicBaseURL,omitempty"`

	// APIBaseURL is the api-server origin a browser uses. It is not the
	// in-cluster Service URL: this one is fetched from the user's machine.
	// +optional
	APIBaseURL string `json:"apiBaseURL,omitempty"`

	// OIDCSecret holds the console's OIDC client secret.
	// +optional
	OIDCSecret *SecretKeyRef `json:"oidcSecret,omitempty"`
}
