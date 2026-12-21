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

package k8smcp

import (
	"context"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

func k8sMcpArgoNamespace(p *platformv1alpha1.SkquadPlatform) string {
	if ns := p.Spec.Components.K8sMcp.ArgoCDNamespace; ns != "" {
		return ns
	}
	return "argocd"
}

func (r reconciler) reconcileK8sMcp(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if err := r.ensureK8sMcpServiceAccount(ctx, p); err != nil {
		return false, err
	}
	if err := components.EnsureSecretOnce(ctx, r.Runtime, p, platform.K8sMcpAuthSecretName(p), p.Namespace, platform.ComponentK8sMcp, true,
		func() (map[string]string, error) {
			token, err := components.RandomPassword()
			if err != nil {
				return nil, err
			}
			return map[string]string{"token": token}, nil
		}); err != nil {
		return false, err
	}
	if err := r.ensureK8sMcpReaders(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureK8sMcpArgoRole(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureK8sMcpService(ctx, p); err != nil {
		return false, err
	}
	return r.ensureK8sMcpDeployment(ctx, p)
}

func (r reconciler) ensureK8sMcpServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
		sa.AutomountServiceAccountToken = ptr.To(true)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

func ReaderRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}},
		{APIGroups: []string{""}, Resources: []string{"pods/log"}, Verbs: []string{"get"}},
		{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: []string{"get", "list"}},
		{APIGroups: []string{""}, Resources: []string{"services"}, Verbs: []string{"get", "list"}},
	}
}

func ArgoRules(apps []string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{"argoproj.io"}, Resources: []string{"applications"}, Verbs: []string{"get", "list"}},
		{APIGroups: []string{"argoproj.io"}, Resources: []string{"applications"}, ResourceNames: apps, Verbs: []string{"patch"}},
	}
}

func (r reconciler) ensureK8sMcpReaders(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	scoped := map[string]bool{}
	for _, ns := range p.Spec.Components.K8sMcp.Namespaces {
		scoped[ns] = true
	}

	for ns := range scoped {
		role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpReaderName(p), Namespace: ns}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
			role.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
			role.Rules = ReaderRules()
			return nil
		}); err != nil {
			return err
		}
		binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpReaderName(p), Namespace: ns}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
			binding.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
			binding.RoleRef = rbacv1.RoleRef{
				APIGroup: "rbac.authorization.k8s.io",
				Kind:     "Role",
				Name:     platform.K8sMcpReaderName(p),
			}
			binding.Subjects = []rbacv1.Subject{{
				Kind:      "ServiceAccount",
				Name:      platform.K8sMcpName(p),
				Namespace: p.Namespace,
			}}
			return nil
		}); err != nil {
			return err
		}
	}

	return r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpReaderName(p), func(ns string) bool { return scoped[ns] })
}

func (r reconciler) ensureK8sMcpArgoRole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	apps := p.Spec.Components.K8sMcp.ArgoCDApps
	argoNS := k8sMcpArgoNamespace(p)

	if len(apps) > 0 {
		role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpArgoRoleName(p), Namespace: argoNS}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
			role.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
			role.Rules = ArgoRules(apps)
			return nil
		}); err != nil {
			return err
		}
		binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpArgoRoleName(p), Namespace: argoNS}}
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
			binding.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
			binding.RoleRef = rbacv1.RoleRef{
				APIGroup: "rbac.authorization.k8s.io",
				Kind:     "Role",
				Name:     platform.K8sMcpArgoRoleName(p),
			}
			binding.Subjects = []rbacv1.Subject{{
				Kind:      "ServiceAccount",
				Name:      platform.K8sMcpName(p),
				Namespace: p.Namespace,
			}}
			return nil
		}); err != nil {
			return err
		}
	}

	return r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpArgoRoleName(p), func(ns string) bool {
		return len(apps) > 0 && ns == argoNS
	})
}

func (r reconciler) cleanStaleK8sMcpRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform, name string, keep func(namespace string) bool,
) error {
	selector := client.MatchingLabels(platform.SelectorFor(p, platform.ComponentK8sMcp))

	var bindings rbacv1.RoleBindingList
	if err := r.List(ctx, &bindings, selector); err != nil {
		return err
	}
	for i := range bindings.Items {
		b := &bindings.Items[i]
		if b.Name != name || keep(b.Namespace) {
			continue
		}
		if err := client.IgnoreNotFound(r.Delete(ctx, b)); err != nil {
			return err
		}
	}

	var roles rbacv1.RoleList
	if err := r.List(ctx, &roles, selector); err != nil {
		return err
	}
	for i := range roles.Items {
		role := &roles.Items[i]
		if role.Name != name || keep(role.Namespace) {
			continue
		}
		if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
			return err
		}
	}
	return nil
}

func (r reconciler) ensureK8sMcpService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentK8sMcp)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       platform.K8sMcpPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r reconciler) ensureK8sMcpDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.K8sMcp
	image := platform.ComponentImage(p, platform.RepoK8sMcp, spec.ComponentSpec)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.K8sMcpName(p), Namespace: p.Namespace},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
		dep.Spec.Replicas = ptr.To(int32(1))
		dep.Spec.RevisionHistoryLimit = ptr.To(int32(3))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentK8sMcp)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentK8sMcp)
		dep.Spec.Template.Spec.ServiceAccountName = platform.K8sMcpName(p)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(true)
		dep.Spec.Template.Spec.EnableServiceLinks = ptr.To(false)
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(65532)),
			RunAsGroup:     ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "auth-token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName: platform.K8sMcpAuthSecretName(p),
				Items:      []corev1.KeyToPath{{Key: "token", Path: "token"}},
			}}},
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "k8s-mcp",
			Image:           image,
			ImagePullPolicy: platform.PullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "http", ContainerPort: platform.K8sMcpPort, Protocol: corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "K8SMCP_ADDR", Value: ":8081"},
				{Name: "K8SMCP_AUTH_TOKEN_FILE", Value: "/etc/k8s-mcp-auth/token"},
				{Name: "K8SMCP_ALLOWED_NAMESPACES", Value: strings.Join(spec.Namespaces, ",")},
				{Name: "K8SMCP_ARGOCD_NAMESPACE", Value: k8sMcpArgoNamespace(p)},
				{Name: "K8SMCP_ARGO_ALLOWED_APPS", Value: strings.Join(spec.ArgoCDApps, ",")},
				{Name: "K8SMCP_MAX_LOG_LINES", Value: "500"},
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "auth-token", MountPath: "/etc/k8s-mcp-auth", ReadOnly: true},
				{Name: "tmp", MountPath: "/tmp"},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				RunAsNonRoot:             ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "http"),
				InitialDelaySeconds: 3,
				PeriodSeconds:       10,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "http"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       15,
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "32Mi", "128Mi"),
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	}); err != nil {
		return false, err
	}
	return components.DeploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: platform.K8sMcpName(p), Namespace: p.Namespace,
	})
}

func (r reconciler) removeK8sMcp(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if err := components.DeleteOwned(ctx, r.Runtime, p, platform.K8sMcpName(p),
		&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}); err != nil {
		return err
	}
	if err := components.DeleteOwned(ctx, r.Runtime, p, platform.K8sMcpAuthSecretName(p), &corev1.Secret{}); err != nil {
		return err
	}
	never := func(string) bool { return false }
	if err := r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpReaderName(p), never); err != nil {
		return err
	}
	return r.cleanStaleK8sMcpRBAC(ctx, p, platform.K8sMcpArgoRoleName(p), never)
}
