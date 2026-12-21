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
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	apiServerPort         = 8080
	apiServerInternalPort = 8081
	apiServerMetricsPort  = 9091
)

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
	return r.ensureServiceAccount(ctx, p, platform.ApiServerName(p), platform.ComponentApiServer)
}

func (r *SkquadPlatformReconciler) ensureApiServerRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.ApiServerName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		role.Rules = []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"secrets"},
				Verbs:     []string{"get", "create", "update", "patch", "delete"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"list", "delete"},
			},
			{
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
				APIGroups:     []string{""},
				Resources:     []string{"configmaps"},
				ResourceNames: []string{"skquad-embedder-config", "skquad-agent-resources"},
				Verbs:         []string{"get", "update", "patch"},
			},
			{
				APIGroups:     []string{"apps"},
				Resources:     []string{"deployments"},
				ResourceNames: []string{platform.LlmGatewayName(p)},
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
			Name:      platform.ApiServerName(p),
			Namespace: p.Namespace,
		},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     platform.ApiServerName(p),
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.ApiServerName(p),
			Namespace: p.Namespace,
		}}
		return controllerutil.SetControllerReference(p, binding, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureApiServerTokenReviewRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := platform.ApiServerTokenReviewName(p)

	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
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
		binding.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.ApiServerName(p),
			Namespace: p.Namespace,
		}}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureTokenAdminServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: platform.TokenAdminName(p), Namespace: p.Namespace},
	}
	if p.Spec.AuthMode != platformv1alpha1.AuthModeToken {
		return client.IgnoreNotFound(r.Delete(ctx, sa))
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		sa.AutomountServiceAccountToken = ptrTo(false)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

func tokenAudience(p *platformv1alpha1.SkquadPlatform) string {
	if p.Spec.TokenAuth != nil && p.Spec.TokenAuth.Audience != "" {
		return p.Spec.TokenAuth.Audience
	}
	return "skquad-console"
}

func tokenSignInCommand(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("kubectl -n %s create token %s --audience=%s --duration=8h",
		p.Namespace, platform.TokenAdminName(p), tokenAudience(p))
}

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
		cm.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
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
		ObjectMeta: metav1.ObjectMeta{Name: platform.ApiServerName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, public, func() error {
		public.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		public.Spec.Type = corev1.ServiceTypeClusterIP
		public.Spec.Selector = platform.SelectorFor(p, platform.ComponentApiServer)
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

	internal := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ApiServerInternalName(p), Namespace: p.Namespace},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, internal, func() error {
		internal.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		internal.Spec.Type = corev1.ServiceTypeClusterIP
		internal.Spec.Selector = platform.SelectorFor(p, platform.ComponentApiServer)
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
		ObjectMeta: metav1.ObjectMeta{Name: platform.ApiServerName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentApiServer)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		dep.Spec.Template.Annotations = map[string]string{
			"prometheus.io/scrape": "true",
			"prometheus.io/port":   strconv.Itoa(apiServerMetricsPort),
			"prometheus.io/path":   "/metrics",
		}
		dep.Spec.Template.Spec.ServiceAccountName = platform.ApiServerName(p)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "api-server",
			Image:           platform.ComponentImage(p, platform.RepoApiServer, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoApiServer, spec.ComponentSpec)),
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
			Resources: platform.WithMemoryDefaults(spec.Resources, "128Mi", "512Mi"),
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
		{Name: "SKQUAD_INTERNAL_AUDIENCE", Value: platform.InternalAudience(p)},
		{Name: "SKQUAD_VERSION", Value: p.Spec.Version},
		{Name: "SKQUAD_AUTH_MODE", Value: p.Spec.AuthMode},
		{Name: "SKQUAD_K8S_ENABLED", Value: "true"},
		{Name: "SKQUAD_K8S_NAMESPACE", Value: p.Namespace},
		{Name: "SKQUAD_AGENT_IMAGE", Value: platform.ComponentImage(p, platform.RepoAgentRuntime, platformv1alpha1.ComponentSpec{})},
		{Name: platform.EnvControlPlaneURL, Value: apiServerURL(p)},
		{Name: "SKQUAD_LLM_GATEWAY_URL", Value: llmGatewayURL(p)},
		{Name: "SKQUAD_LITELLM_ADMIN_URL", Value: llmGatewayURL(p)},
		{Name: "SKQUAD_LLM_GATEWAY_DEPLOYMENT", Value: platform.LlmGatewayName(p)},
		secretEnv("SKQUAD_LITELLM_MASTER_KEY", masterKeyName, masterKeyKey),
		secretEnv("SKQUAD_GATEWAY_CALLBACK_TOKEN", masterKeyName, masterKeyKey),
		secretEnv("SKQUAD_DATABASE_URL", dbName, dbKey),
		{Name: "SKQUAD_MEMORY_EMBEDDINGS_ENABLED", Value: strconv.FormatBool(platform.EmbedderEnabled(p))},
		{Name: "SKQUAD_AGENT_EGRESS_ENABLED", Value: strconv.FormatBool(platform.AgentEgressEnabled(p))},
	}

	if platform.EmbedderEnabled(p) {
		env = append(env, corev1.EnvVar{
			Name:  "SKQUAD_MEMORY_EMBEDDER_URL",
			Value: fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/v1", platform.EmbedderName(p), p.Namespace, embedderPort),
		})
	}

	if platform.ToolPlaneEnabled(p) {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_TOOL_GATEWAY_URL", Value: toolGatewayURL(p)},
			corev1.EnvVar{Name: "SKQUAD_INTERNAL_WORKLOAD_ROLES", Value: platform.GatewayServiceAccountUsername(p) + "=gateway"},
		)
	}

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
		admins := []string{platform.TokenAdminUsername(p)}
		if p.Spec.TokenAuth != nil {
			admins = append(admins, p.Spec.TokenAuth.AdditionalAdmins...)
		}
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_TOKEN_AUTH_AUDIENCE", Value: tokenAudience(p)},
			corev1.EnvVar{Name: "SKQUAD_TOKEN_AUTH_ADMINS", Value: strings.Join(admins, ",")},
		)
	case platformv1alpha1.AuthModeDev:
		if p.Spec.DevAuth != nil && p.Spec.DevAuth.AllowRemote {
			env = append(env, corev1.EnvVar{Name: "SKQUAD_DEV_AUTH_ALLOW_REMOTE", Value: "true"})
		}
	}

	if bg := p.Spec.BreakGlass; bg != nil && bg.CredentialsSecret != nil {
		env = append(env,
			optionalSecretEnv("SKQUAD_BREAKGLASS_PASSWORD_HASH", bg.CredentialsSecret.Name, "password-hash"),
			optionalSecretEnv("SKQUAD_BREAKGLASS_JWT_KEY", bg.CredentialsSecret.Name, "jwt-key"),
		)
	}

	return env
}

func apiServerURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local", platform.ApiServerName(p), p.Namespace)
}

func breakGlassConfigName(p *platformv1alpha1.SkquadPlatform) string {
	return p.Name + "-breakglass"
}
