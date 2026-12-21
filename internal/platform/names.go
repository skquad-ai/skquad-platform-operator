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

// Package platform holds pure functions of a SkquadPlatform spec: names,
// labels, profiles, images and resource defaults. Nothing here touches the
// cluster; every function maps the spec to a value, so any package may use
// it without importing the controller.
package platform

import (
	"fmt"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	ComponentPostgres        = "postgres"
	ComponentApiServer       = "api-server"
	ComponentLlmGateway      = "llm-gateway"
	ComponentToolGateway     = "tool-gateway"
	ComponentFenceCanary     = "fence-canary"
	ComponentWebConsole      = "web-console"
	ComponentEmbedder        = "embedder"
	ComponentOperator        = "operator"
	ComponentBrowserService  = "browser-service"
	ComponentHTTPProxy       = "http-proxy"
	ComponentTerminalService = "terminal-service"
	ComponentSSHCA           = "ssh-ca"
	ComponentK8sMcp          = "k8s-mcp"
)

func ComponentName(p *platformv1alpha1.SkquadPlatform, component string) string {
	return p.Name + "-" + component
}

func SkquadOperatorName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentOperator)
}

func SkquadOperatorClusterRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + SkquadOperatorName(p)
}

func WebConsoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-web"
}

func EmbedderName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentEmbedder)
}

func ToolGatewayName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentToolGateway)
}

func ToolGatewaySecretName(p *platformv1alpha1.SkquadPlatform) string {
	return ToolGatewayName(p)
}

func FenceCanaryName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentFenceCanary)
}

func GatewayServiceAccountUsername(p *platformv1alpha1.SkquadPlatform) string {
	return "system:serviceaccount:" + p.Namespace + ":" + ToolGatewayName(p)
}

func PostgresName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentPostgres)
}

func PostgresSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return PostgresName(p)
}

func ApiServerName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentApiServer)
}

func ApiServerInternalName(p *platformv1alpha1.SkquadPlatform) string {
	return ApiServerName(p) + "-internal"
}

func ApiServerTokenReviewName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + ApiServerName(p)
}

func TokenAdminName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-admin"
}

func TokenAdminUsername(p *platformv1alpha1.SkquadPlatform) string {
	return "system:serviceaccount:" + p.Namespace + ":" + TokenAdminName(p)
}

func InternalAudience(p *platformv1alpha1.SkquadPlatform) string {
	return ApiServerName(p) + "." + p.Namespace + ".svc/internal"
}

func LlmGatewayName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentLlmGateway)
}

func LlmGatewaySecretName(p *platformv1alpha1.SkquadPlatform) string {
	return LlmGatewayName(p)
}

func BrowserNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-browser"
}

func EgressNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-egress"
}

func TerminalNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-terminal"
}

func BrowserServiceName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentBrowserService)
}

func BrowserTokenSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return BrowserServiceName(p) + "-internal-token"
}

func HTTPProxyName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentHTTPProxy)
}

func HTTPProxyCallersName(p *platformv1alpha1.SkquadPlatform) string {
	return EgressNamespaceName(p) + ":" + HTTPProxyName(p) + "-callers"
}

func HTTPProxyURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", HTTPProxyName(p), EgressNamespaceName(p), HTTPProxyPort)
}

func TerminalServiceName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentTerminalService)
}

func TerminalTokenSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return TerminalServiceName(p) + "-internal-token"
}

func TerminalRecordingSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return TerminalServiceName(p) + "-recording"
}

func StepCAName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-step-ca"
}

func StepCAPasswordsName(p *platformv1alpha1.SkquadPlatform) string {
	return StepCAName(p) + "-passwords"
}

func StepCADataName(p *platformv1alpha1.SkquadPlatform) string {
	return StepCAName(p) + "-data"
}

func K8sMcpName(p *platformv1alpha1.SkquadPlatform) string {
	return ComponentName(p, ComponentK8sMcp)
}

func K8sMcpAuthSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return K8sMcpName(p) + "-auth"
}

func K8sMcpReaderName(p *platformv1alpha1.SkquadPlatform) string {
	return K8sMcpName(p) + "-reader"
}

func K8sMcpArgoRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return K8sMcpName(p) + "-argocd"
}

func SquadBrowserClusterRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-operator-squad-browser"
}

// #nosec G101 -- the Secret's NAME, fixed by upstream's custody convention;
// the token inside is minted at install.
const BrowserMcpCustodySecretName = "skquad-mcp-736b7175-6164-4000-8000-0000000000b0"

const EnvControlPlaneURL = "SKQUAD_CONTROL_PLANE_URL"

func LabelsFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "skquad",
		"app.kubernetes.io/instance":   p.Name,
		"app.kubernetes.io/component":  component,
		"app.kubernetes.io/managed-by": "skquad-platform-operator",
	}
}

func SelectorFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":      "skquad",
		"app.kubernetes.io/instance":  p.Name,
		"app.kubernetes.io/component": component,
	}
}
