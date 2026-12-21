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

// Component names as they appear in status.components and in the names of
// the objects each one owns.
const (
	ComponentPostgres    = "postgres"
	ComponentApiServer   = "api-server"
	ComponentLlmGateway  = "llm-gateway"
	ComponentToolGateway = "tool-gateway"
	ComponentFenceCanary = "fence-canary"
	ComponentWebConsole  = "web-console"
	ComponentEmbedder    = "embedder"
	ComponentOperator    = "operator"
)

// componentName is the one rule for naming an object a component owns. A
// new component needs no new rule, only its constant above.
func componentName(p *platformv1alpha1.SkquadPlatform, component string) string {
	return p.Name + "-" + component
}

func skquadOperatorName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentOperator)
}

// skquadOperatorClusterRoleName is namespaced by ':' for the same reason
// the api-server's is: ':' cannot appear in a namespace name, so two
// installs can never collide.
func skquadOperatorClusterRoleName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + skquadOperatorName(p)
}

// webConsoleName does not follow componentName: its objects have been
// named "-web" since the first release, and deriving it from
// ComponentWebConsole would rename live Deployments and Services.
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

// gatewayServiceAccountUsername is the exact name the api-server matches
// when deciding whether a caller on its internal listener may act as the
// gateway. Exact, never a pattern: a wildcard would let any
// ServiceAccount in the namespace take the role.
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

// apiServerInternalName is the Service in front of the api-server's second
// listener, where /internal/v1 is served. Separate from the public Service
// so a NetworkPolicy can open it to internal callers alone.
func apiServerInternalName(p *platformv1alpha1.SkquadPlatform) string {
	return apiServerName(p) + "-internal"
}

// apiServerTokenReviewName names the one cluster-scoped object the
// api-server needs. The ':' separator cannot appear in a namespace name, so
// two installs can never collide on it -- a '-' would let namespace
// "foo-bar" + name "baz" meet namespace "foo" + name "bar-baz".
func apiServerTokenReviewName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Namespace + ":" + apiServerName(p)
}

// tokenAdminName is the ServiceAccount `kubectl create token` mints console
// sign-in tokens for in token mode. It carries no RBAC: it exists only to be
// a name tokens can be created against, so whoever may create
// serviceaccounts/token in the namespace signs in as platform admin.
func tokenAdminName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-admin"
}

// tokenAdminUsername is the exact username a TokenReview reports for the
// admin ServiceAccount, which is how the api-server's allow list spells it.
func tokenAdminUsername(p *platformv1alpha1.SkquadPlatform) string {
	return "system:serviceaccount:" + p.Namespace + ":" + tokenAdminName(p)
}

// internalAudience is the audience the api-server requires on the projected
// ServiceAccount tokens its internal callers present. It must not be a
// kube-apiserver audience: a token minted for that would otherwise work
// against the Kubernetes API as well.
func internalAudience(p *platformv1alpha1.SkquadPlatform) string {
	return apiServerName(p) + "." + p.Namespace + ".svc/internal"
}

func llmGatewayName(p *platformv1alpha1.SkquadPlatform) string {
	return componentName(p, ComponentLlmGateway)
}

func llmGatewaySecretName(p *platformv1alpha1.SkquadPlatform) string {
	return llmGatewayName(p)
}

// envControlPlaneURL is set by every component that calls the control
// plane. Named once so a rename upstream cannot be half-applied.
const envControlPlaneURL = "SKQUAD_CONTROL_PLANE_URL"

// labelsFor is the label set every owned object carries. The component
// label is what tells two Deployments of the same platform apart.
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
