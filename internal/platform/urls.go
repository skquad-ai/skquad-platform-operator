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
	"fmt"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// Ports that appear in cross-component URLs. A component binding one of these
// must use the same constant, so the URL and the container stay in step.
const (
	ApiServerInternalPort = 8081
	HTTPProxyPort         = 8888
	LlmGatewayPort        = 4000
	ToolGatewayPort       = 8080
	TerminalServicePort   = 8091
	StepCAPort            = 9000
	BrowserServicePort    = 8090
	K8sMcpPort            = 8081
	EmbedderPort          = 8080
)

func TokenAudience(p *platformv1alpha1.SkquadPlatform) string {
	if p.Spec.TokenAuth != nil && p.Spec.TokenAuth.Audience != "" {
		return p.Spec.TokenAuth.Audience
	}
	return "skquad-console"
}

func TokenSignInCommand(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("kubectl -n %s create token %s --audience=%s --duration=8h",
		p.Namespace, TokenAdminName(p), TokenAudience(p))
}

func ApiServerURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local", ApiServerName(p), p.Namespace)
}

func ApiServerInternalURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		ApiServerInternalName(p), p.Namespace, ApiServerInternalPort)
}

func LlmGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", LlmGatewayName(p), p.Namespace, LlmGatewayPort)
}

func ToolGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		ToolGatewayName(p), p.Namespace, ToolGatewayPort)
}

func TerminalServiceURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		TerminalServiceName(p), TerminalNamespaceName(p), TerminalServicePort)
}

func StepCAURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("https://%s.%s.svc.cluster.local:%d", StepCAName(p), TerminalNamespaceName(p), StepCAPort)
}

func ClusterCIDRs(p *platformv1alpha1.SkquadPlatform) []string {
	return p.Spec.Components.ToolGateway.ClusterCIDRs
}
