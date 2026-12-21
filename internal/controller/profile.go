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

func profileOf(p *platformv1alpha1.SkquadPlatform) platformv1alpha1.Profile {
	if p.Spec.Profile == "" {
		return platformv1alpha1.ProfileStandard
	}
	return p.Spec.Profile
}

func atLeastStandard(p *platformv1alpha1.SkquadPlatform) bool {
	return profileOf(p) == platformv1alpha1.ProfileStandard
}

func override(enabled *bool, fromProfile bool) bool {
	if enabled != nil {
		return *enabled
	}
	return fromProfile
}

func webConsoleEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.WebConsole.Enabled, true)
}

func toolPlaneEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.ToolGateway.Enabled, atLeastStandard(p))
}

func embedderEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.Embedder.Enabled, atLeastStandard(p))
}

func browserServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.BrowserService.Enabled, atLeastStandard(p))
}

func terminalServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.TerminalService.Enabled, atLeastStandard(p))
}

func agentEgressEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.AgentEgress.Enabled,
		atLeastStandard(p) && p.Spec.Components.AgentEgress.SpoofDrillPassedOn != "")
}

func httpProxyEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return browserServiceEnabled(p) || agentEgressEnabled(p)
}

func k8sMcpEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	scoped := len(p.Spec.Components.K8sMcp.Namespaces) > 0 || len(p.Spec.Components.K8sMcp.ArgoCDApps) > 0
	return override(p.Spec.Components.K8sMcp.Enabled, atLeastStandard(p) && scoped)
}
