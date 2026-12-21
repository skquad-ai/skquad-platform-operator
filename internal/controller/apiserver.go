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
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	apiServerPort         = 8080
	apiServerInternalPort = 8081
	apiServerMetricsPort  = 9091
)

// reconcileApiServer brings up the control plane and reports whether it is
// ready. It must not be called before the database is ready: the api-server
// runs its migrations while constructing its store and exits if the
// database is unreachable.
func (r *SkquadPlatformReconciler) reconcileApiServer(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if err := r.ensureApiServerServiceAccount(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureApiServerRBAC(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureApiServerTokenReviewRBAC(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureTokenAdminServiceAccount(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureBreakGlassConfig(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureApiServerServices(ctx, p); err != nil {
		return false, err
	}
	return r.ensureApiServerDeployment(ctx, p)
}

func (r *SkquadPlatformReconciler) ensureApiServerServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.ensureServiceAccount(ctx, p, apiServerName(p), ComponentApiServer)
}

// ensureApiServerRBAC grants the control plane what it needs inside its own
// namespace, and nothing cluster-wide. Agent namespaces are granted
// separately, per squad, which is not this phase's business.
func (r *SkquadPlatformReconciler) ensureApiServerRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      apiServerName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentApiServer)
		role.Rules = []rbacv1.PolicyRule{
			{
				// Provider API keys pasted into the Settings UI are stored
				// as Secrets in this namespace.
				APIGroups: []string{""},
				Resources: []string{"secrets"},
				Verbs:     []string{"get", "create", "update", "patch", "delete"},
			},
			{
				// The Restart Agent button deletes agent pods by label; the
				// owning Deployment brings them back.
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"list", "delete"},
			},
			{
				// The workspace explorer runs file commands inside a
				// running agent pod. The exec client GETs the subresource
				// to upgrade to a websocket, hence get as well as create.
				APIGroups: []string{""},
				Resources: []string{"pods/exec"},
				Verbs:     []string{"get", "create"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"configmaps"},
				Verbs:     []string{"create"},
			},
			{
				// Settings writes the embedder runtime and agent resource
				// overrides here. create cannot be name-scoped, so it is
				// granted above; everything else is pinned to these two.
				APIGroups:     []string{""},
				Resources:     []string{"configmaps"},
				ResourceNames: []string{"skquad-embedder-config", "skquad-agent-resources"},
				Verbs:         []string{"get", "update", "patch"},
			},
			{
				// LiteLLM's router only picks up database-persisted models
				// when it restarts, so changing a model deployment has the
				// control plane roll the gateway. Pinned to that one
				// Deployment: this is a patch verb on apps.
				APIGroups:     []string{"apps"},
				Resources:     []string{"deployments"},
				ResourceNames: []string{llmGatewayName(p)},
				Verbs:         []string{"get", "patch"},
			},
			{
				APIGroups: []string{"skquad.io"},
				Resources: []string{"squads", "agents"},
				Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
			},
		}
		return controllerutil.SetControllerReference(p, role, r.Scheme)
	})
	if err != nil {
		return err
	}

	binding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      apiServerName(p),
			Namespace: p.Namespace,
		},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = labelsFor(p, ComponentApiServer)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     apiServerName(p),
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      apiServerName(p),
			Namespace: p.Namespace,
		}}
		return controllerutil.SetControllerReference(p, binding, r.Scheme)
	})
	return err
}

// ensureApiServerTokenReviewRBAC grants the one cluster-scoped permission
// the control plane holds: creating TokenReviews, so it can validate the
// projected ServiceAccount tokens internal callers present on its internal
// listener. That is the whole scope -- no get or list on anything.
//
// These two objects are cluster-scoped, so a namespaced owner cannot be set
// on them: Kubernetes garbage collection would delete them immediately,
// treating the reference as invalid. They are removed by the finalizer
// instead. Leaving them behind would be worse than untidy -- a
// ClusterRoleBinding naming a deleted ServiceAccount silently grants again
// the moment a ServiceAccount of that name reappears in that namespace.
func (r *SkquadPlatformReconciler) ensureApiServerTokenReviewRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := apiServerTokenReviewName(p)

	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentApiServer)
		role.Rules = []rbacv1.PolicyRule{{
			APIGroups: []string{"authentication.k8s.io"},
			Resources: []string{"tokenreviews"},
			Verbs:     []string{"create"},
		}}
		return nil
	})
	if err != nil {
		return err
	}

	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = labelsFor(p, ComponentApiServer)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      apiServerName(p),
			Namespace: p.Namespace,
		}}
		return nil
	})
	return err
}

// ensureTokenAdminServiceAccount creates the admin ServiceAccount token
// mode signs people in as, and takes it away again in any other mode:
// reconciliation is level-triggered, so an auth mode switched off has to
// mean the account is gone, not left over as a working sign-in.
func (r *SkquadPlatformReconciler) ensureTokenAdminServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: tokenAdminName(p), Namespace: p.Namespace},
	}
	if p.Spec.AuthMode != platformv1alpha1.AuthModeToken {
		return client.IgnoreNotFound(r.Delete(ctx, sa))
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = labelsFor(p, ComponentApiServer)
		// Its tokens are minted by hand with `kubectl create token`; no pod
		// ever runs as it, so nothing should ever mount one automatically.
		sa.AutomountServiceAccountToken = ptrTo(false)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

// tokenAudience is the audience a console sign-in token must carry. The
// fallback mirrors the CRD default, for stored objects that predate it.
func tokenAudience(p *platformv1alpha1.SkquadPlatform) string {
	if p.Spec.TokenAuth != nil && p.Spec.TokenAuth.Audience != "" {
		return p.Spec.TokenAuth.Audience
	}
	return "skquad-console"
}

// tokenSignInCommand is the command that mints a sign-in token. The console
// shows it on its sign-in screen, so it has to be pasteable as written.
func tokenSignInCommand(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("kubectl -n %s create token %s --audience=%s --duration=8h",
		p.Namespace, tokenAdminName(p), tokenAudience(p))
}

// ensureBreakGlassConfig writes the emergency-login toggles. The on/off
// switch lives in a ConfigMap rather than the Secret so it can be flipped
// without re-sealing a credential. The ConfigMap is written even when
// break-glass is off, so that turning it off is an explicit "false" the
// api-server reads rather than an absent variable it has to guess about.
func (r *SkquadPlatformReconciler) ensureBreakGlassConfig(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	bg := p.Spec.BreakGlass
	if bg == nil {
		bg = &platformv1alpha1.BreakGlassSpec{}
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      breakGlassConfigName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Labels = labelsFor(p, ComponentApiServer)
		cm.Data = map[string]string{
			"SKQUAD_BREAKGLASS_ENABLED":       strconv.FormatBool(bg.Enabled),
			"SKQUAD_BREAKGLASS_USERNAME":      cmp.Or(bg.Username, "breakglass"),
			"SKQUAD_BREAKGLASS_TOKEN_TTL":     cmp.Or(bg.TokenTTL, "60m"),
			"SKQUAD_BREAKGLASS_MAX_ATTEMPTS":  strconv.Itoa(int(cmp.Or(bg.MaxAttempts, 5))),
			"SKQUAD_BREAKGLASS_WINDOW":        cmp.Or(bg.Window, "15m"),
			"SKQUAD_BREAKGLASS_ALLOWED_CIDRS": strings.Join(bg.AllowedCIDRs, ","),
		}
		return controllerutil.SetControllerReference(p, cm, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureApiServerServices(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	public := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: apiServerName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, public, func() error {
		public.Labels = labelsFor(p, ComponentApiServer)
		public.Spec.Type = corev1.ServiceTypeClusterIP
		public.Spec.Selector = selectorFor(p, ComponentApiServer)
		public.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       80,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, public, r.Scheme)
	})
	if err != nil {
		return err
	}

	// The internal listener gets a Service of its own so that a
	// NetworkPolicy can open /internal/v1 to its few callers without also
	// opening the public API to them.
	internal := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: apiServerInternalName(p), Namespace: p.Namespace},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, internal, func() error {
		internal.Labels = labelsFor(p, ComponentApiServer)
		internal.Spec.Type = corev1.ServiceTypeClusterIP
		internal.Spec.Selector = selectorFor(p, ComponentApiServer)
		internal.Spec.Ports = []corev1.ServicePort{{
			Name:       "internal",
			Port:       apiServerInternalPort,
			TargetPort: intstr.FromString("internal"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, internal, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureApiServerDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.ApiServer

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: apiServerName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentApiServer)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentApiServer)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentApiServer)
		dep.Spec.Template.Annotations = map[string]string{
			"prometheus.io/scrape": "true",
			"prometheus.io/port":   strconv.Itoa(apiServerMetricsPort),
			"prometheus.io/path":   "/metrics",
		}
		dep.Spec.Template.Spec.ServiceAccountName = apiServerName(p)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "api-server",
			Image:           componentImage(p, repoApiServer, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{
				{Name: "http", ContainerPort: apiServerPort, Protocol: corev1.ProtocolTCP},
				{Name: "internal", ContainerPort: apiServerInternalPort, Protocol: corev1.ProtocolTCP},
				{Name: "metrics", ContainerPort: apiServerMetricsPort, Protocol: corev1.ProtocolTCP},
			},
			EnvFrom: []corev1.EnvFromSource{{
				ConfigMapRef: &corev1.ConfigMapEnvSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: breakGlassConfigName(p)},
				},
			}},
			Env:       r.apiServerEnv(p),
			Resources: spec.Resources,
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/healthz", "http"),
				InitialDelaySeconds: 10,
				PeriodSeconds:       10,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:  httpProbe("/healthz", "http"),
				PeriodSeconds: 5,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func (r *SkquadPlatformReconciler) apiServerEnv(p *platformv1alpha1.SkquadPlatform) []corev1.EnvVar {
	dbName, dbKey := databaseSecretRef(p)
	masterKeyName, masterKeyKey := masterKeySecretRef(p)

	env := []corev1.EnvVar{
		{Name: "SKQUAD_ADDR", Value: fmt.Sprintf(":%d", apiServerPort)},
		{Name: "SKQUAD_INTERNAL_ADDR", Value: fmt.Sprintf(":%d", apiServerInternalPort)},
		{Name: "SKQUAD_METRICS_ADDR", Value: fmt.Sprintf(":%d", apiServerMetricsPort)},
		{Name: "SKQUAD_INTERNAL_AUDIENCE", Value: internalAudience(p)},
		{Name: "SKQUAD_VERSION", Value: p.Spec.Version},
		{Name: "SKQUAD_AUTH_MODE", Value: p.Spec.AuthMode},
		{Name: "SKQUAD_K8S_ENABLED", Value: "true"},
		{Name: "SKQUAD_K8S_NAMESPACE", Value: p.Namespace},
		{Name: "SKQUAD_AGENT_IMAGE", Value: componentImage(p, repoAgentRuntime, platformv1alpha1.ComponentSpec{})},
		{Name: envControlPlaneURL, Value: apiServerURL(p)},
		{Name: "SKQUAD_LLM_GATEWAY_URL", Value: llmGatewayURL(p)},
		{Name: "SKQUAD_LITELLM_ADMIN_URL", Value: llmGatewayURL(p)},
		{Name: "SKQUAD_LLM_GATEWAY_DEPLOYMENT", Value: llmGatewayName(p)},
		{Name: "SKQUAD_TOOL_GATEWAY_URL", Value: toolGatewayURL(p)},
		// Which exact ServiceAccount may act as the gateway on the internal
		// listener. TokenReview says who a caller is; this says what that
		// caller is allowed to be.
		{Name: "SKQUAD_INTERNAL_WORKLOAD_ROLES", Value: gatewayServiceAccountUsername(p) + "=gateway"},
		secretEnv("SKQUAD_LITELLM_MASTER_KEY", masterKeyName, masterKeyKey),
		secretEnv("SKQUAD_GATEWAY_CALLBACK_TOKEN", masterKeyName, masterKeyKey),
		secretEnv("SKQUAD_DATABASE_URL", dbName, dbKey),
		// Switched off unless the embedder is actually running. Pointing
		// the control plane at a Service that does not exist would have
		// every memory write fail slowly instead of being plainly off.
		{Name: "SKQUAD_MEMORY_EMBEDDINGS_ENABLED", Value: strconv.FormatBool(embedderEnabled(p))},
	}

	if embedderEnabled(p) {
		env = append(env, corev1.EnvVar{
			Name:  "SKQUAD_MEMORY_EMBEDDER_URL",
			Value: fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/v1", embedderName(p), p.Namespace, embedderPort),
		})
	}

	// Each mode renders only its own settings. Leaving the other mode's
	// behind would have an api-server image that reads them regardless of
	// mode act on a configuration nobody is looking at any more.
	switch p.Spec.AuthMode {
	case platformv1alpha1.AuthModeOIDC:
		if p.Spec.OIDC != nil {
			env = append(env,
				corev1.EnvVar{Name: "SKQUAD_OIDC_ISSUER", Value: p.Spec.OIDC.Issuer},
				corev1.EnvVar{Name: "SKQUAD_OIDC_AUDIENCE", Value: p.Spec.OIDC.Audience},
			)
			if len(p.Spec.OIDC.AdminGroups) > 0 {
				env = append(env, corev1.EnvVar{
					Name:  "SKQUAD_OIDC_ADMIN_GROUPS",
					Value: strings.Join(p.Spec.OIDC.AdminGroups, ","),
				})
			}
		}
	case platformv1alpha1.AuthModeToken:
		// The allow list always admits the operator-made admin account;
		// additionalAdmins only ever widens it.
		admins := []string{tokenAdminUsername(p)}
		if p.Spec.TokenAuth != nil {
			admins = append(admins, p.Spec.TokenAuth.AdditionalAdmins...)
		}
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_TOKEN_AUTH_AUDIENCE", Value: tokenAudience(p)},
			corev1.EnvVar{Name: "SKQUAD_TOKEN_AUTH_ADMINS", Value: strings.Join(admins, ",")},
		)
	case platformv1alpha1.AuthModeDev:
		// Absent means loopback only, which inside a cluster means
		// `kubectl port-forward`. Rendering it false would read the same
		// to the api-server but suggest the choice was considered.
		if p.Spec.DevAuth != nil && p.Spec.DevAuth.AllowRemote {
			env = append(env, corev1.EnvVar{Name: "SKQUAD_DEV_AUTH_ALLOW_REMOTE", Value: "true"})
		}
	}

	// Both are optional so a platform with break-glass off never blocks on
	// a Secret it does not need. With it on, the api-server fails loudly at
	// startup rather than serving a broken emergency path.
	if bg := p.Spec.BreakGlass; bg != nil && bg.CredentialsSecret != nil {
		env = append(env,
			optionalSecretEnv("SKQUAD_BREAKGLASS_PASSWORD_HASH", bg.CredentialsSecret.Name, "password-hash"),
			optionalSecretEnv("SKQUAD_BREAKGLASS_JWT_KEY", bg.CredentialsSecret.Name, "jwt-key"),
		)
	}

	return env
}

func apiServerURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local", apiServerName(p), p.Namespace)
}

func breakGlassConfigName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-breakglass"
}
