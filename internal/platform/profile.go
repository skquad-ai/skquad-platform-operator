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

package platform

import (
	"k8s.io/apimachinery/pkg/api/meta"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

func ProfileOf(p *platformv1alpha1.SkquadPlatform) platformv1alpha1.Profile {
	if p.Spec.Profile == "" {
		return platformv1alpha1.ProfileStandard
	}
	return p.Spec.Profile
}

func AtLeastStandard(p *platformv1alpha1.SkquadPlatform) bool {
	return ProfileOf(p) == platformv1alpha1.ProfileStandard
}

func override(enabled *bool, fromProfile bool) bool {
	if enabled != nil {
		return *enabled
	}
	return fromProfile
}

func WebConsoleEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.WebConsole.Enabled, true)
}

func ToolPlaneEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	leftOut := !AtLeastStandard(p) &&
		meta.IsStatusConditionTrue(p.Status.Conditions, platformv1alpha1.ConditionToolGatewayLeftOut)
	return override(p.Spec.Components.ToolGateway.Enabled, !leftOut)
}

func EmbedderEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.Embedder.Enabled, AtLeastStandard(p))
}

func BrowserServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.BrowserService.Enabled, AtLeastStandard(p))
}

func TerminalServiceEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.TerminalService.Enabled, AtLeastStandard(p))
}

func AgentEgressEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return override(p.Spec.Components.AgentEgress.Enabled,
		AtLeastStandard(p) && p.Spec.Components.AgentEgress.SpoofDrillPassedOn != "")
}

func HTTPProxyEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return BrowserServiceEnabled(p) || AgentEgressEnabled(p)
}

func K8sMcpEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	scoped := len(p.Spec.Components.K8sMcp.Namespaces) > 0 || len(p.Spec.Components.K8sMcp.ArgoCDApps) > 0
	return override(p.Spec.Components.K8sMcp.Enabled, AtLeastStandard(p) && scoped)
}
