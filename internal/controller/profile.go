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

package controller

import (
	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// The profile picks a component set; a component's own Enabled overrides
// it. One function decides each component, so the answer cannot differ
// between the place that creates the object and the place that counts it
// as ready.
//
// Postgres, the api-server and the two gateways are in every profile and
// have no switch: a platform without them is not a platform.

func profileOf(p *platformv1alpha1.SkquadPlatform) platformv1alpha1.Profile {
	if p.Spec.Profile == "" {
		return platformv1alpha1.ProfileStandard
	}
	return p.Spec.Profile
}

// atLeastStandard reports whether the profile includes the standard set.
func atLeastStandard(p *platformv1alpha1.SkquadPlatform) bool {
	switch profileOf(p) {
	case platformv1alpha1.ProfileStandard, platformv1alpha1.ProfileComplete:
		return true
	}
	return false
}

func isComplete(p *platformv1alpha1.SkquadPlatform) bool {
	return profileOf(p) == platformv1alpha1.ProfileComplete
}

// override applies a component's own switch, falling back to the profile.
func override(enabled *bool, fromProfile bool) bool {
	if enabled != nil {
		return *enabled
	}
	return fromProfile
}

func webConsoleEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.WebConsole.Enabled, atLeastStandard(p))
}

func embedderEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.Embedder.Enabled, atLeastStandard(p))
}

func browserServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.BrowserService.Enabled, isComplete(p))
}

func terminalServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.TerminalService.Enabled, isComplete(p))
}

func agentEgressEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.AgentEgress.Enabled, isComplete(p))
}

// k8sMcpEnabled is off at every profile. The server acts on a cluster, and
// it is only useful once someone has written an explicit namespace scope
// and ArgoCD allowlist; it fails closed without them. Nobody should get it
// by choosing a profile.
func k8sMcpEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.K8sMcp.Enabled, false)
}
