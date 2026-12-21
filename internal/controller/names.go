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

func componentName(p *platformv1alpha1.SkquadPlatform, component string) string {
	return p.Name + "-" + component
}

func skquadOperatorName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentOperator)
}

func skquadOperatorClusterRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + skquadOperatorName(p)
}

func webConsoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-web"
}

func embedderName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentEmbedder)
}

func toolGatewayName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentToolGateway)
}

func toolGatewaySecretName(p *platformv1alpha1.SkquadPlatform) string {
	return toolGatewayName(p)
}

func fenceCanaryName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentFenceCanary)
}

func gatewayServiceAccountUsername(p *platformv1alpha1.SkquadPlatform) string {
	return "system:serviceaccount:" + p.Namespace + ":" + toolGatewayName(p)
}

func postgresName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentPostgres)
}

func postgresSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return postgresName(p)
}

func apiServerName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentApiServer)
}

func apiServerInternalName(p *platformv1alpha1.SkquadPlatform) string {
	return apiServerName(p) + "-internal"
}

func apiServerTokenReviewName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + apiServerName(p)
}

func tokenAdminName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-admin"
}

func tokenAdminUsername(p *platformv1alpha1.SkquadPlatform) string {
	return "system:serviceaccount:" + p.Namespace + ":" + tokenAdminName(p)
}

func internalAudience(p *platformv1alpha1.SkquadPlatform) string {
	return apiServerName(p) + "." + p.Namespace + ".svc/internal"
}

func llmGatewayName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentLlmGateway)
}

func llmGatewaySecretName(p *platformv1alpha1.SkquadPlatform) string {
	return llmGatewayName(p)
}

func browserNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-browser"
}

func egressNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-egress"
}

func terminalNamespaceName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + "-terminal"
}

func browserServiceName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentBrowserService)
}

func browserTokenSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return browserServiceName(p) + "-internal-token"
}

func httpProxyName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentHTTPProxy)
}

func httpProxyCallersName(p *platformv1alpha1.SkquadPlatform) string {
	return egressNamespaceName(p) + ":" + httpProxyName(p) + "-callers"
}

func httpProxyURL(p *platformv1alpha1.SkquadPlatform) string {
	return "http://" + httpProxyName(p) + "." + egressNamespaceName(p) + ".svc.cluster.local:8888"
}

func terminalServiceName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentTerminalService)
}

func terminalTokenSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return terminalServiceName(p) + "-internal-token"
}

func terminalRecordingSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return terminalServiceName(p) + "-recording"
}

func stepCAName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-step-ca"
}

func stepCAPasswordsName(p *platformv1alpha1.SkquadPlatform) string {
	return stepCAName(p) + "-passwords"
}

func stepCADataName(p *platformv1alpha1.SkquadPlatform) string {
	return stepCAName(p) + "-data"
}

func k8sMcpName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentK8sMcp)
}

func k8sMcpAuthSecretName(p *platformv1alpha1.SkquadPlatform) string {
	return k8sMcpName(p) + "-auth"
}

func k8sMcpReaderName(p *platformv1alpha1.SkquadPlatform) string {
	return k8sMcpName(p) + "-reader"
}

func k8sMcpArgoRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return k8sMcpName(p) + "-argocd"
}

func squadBrowserClusterRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-operator-squad-browser"
}

// #nosec G101 -- the Secret's NAME, fixed by upstream's custody convention;
// the token inside is minted at install.
const browserMcpCustodySecretName = "skquad-mcp-736b7175-6164-4000-8000-0000000000b0"

const envControlPlaneURL = "SKQUAD_CONTROL_PLANE_URL"

func labelsFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "skquad",
		"app.kubernetes.io/instance":   p.Name,
		"app.kubernetes.io/component":  component,
		"app.kubernetes.io/managed-by": "skquad-platform-operator",
	}
}

func selectorFor(p *platformv1alpha1.SkquadPlatform, component string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":      "skquad",
		"app.kubernetes.io/instance":  p.Name,
		"app.kubernetes.io/component": component,
	}
}
