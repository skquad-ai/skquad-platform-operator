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
	"context"
	"encoding/json"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const agentWorkspaceExecRole = "skquad-api-agent-workspace-exec"

const squadQuotaName = "skquad-squad-quota"

func (r *SkquadPlatformReconciler) reconcileSkquadOperator(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if err := r.ensureOperatorServiceAccount(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureOperatorRBAC(ctx, p); err != nil {
		return false, err
	}
	return r.ensureOperatorDeployment(ctx, p)
}

func (r *SkquadPlatformReconciler) ensureOperatorServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.ensureServiceAccount(ctx, p, skquadOperatorName(p), ComponentOperator)
}

func (r *SkquadPlatformReconciler) ensureOperatorRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := skquadOperatorClusterRoleName(p)

	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentOperator)
		role.Rules = skquadOperatorRules(p)
		return nil
	}); err != nil {
		return err
	}

	squadBrowser := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: squadBrowserClusterRoleName(p)}}
	if browserServiceEnabled(p) {
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, squadBrowser, func() error {
			squadBrowser.Labels = labelsFor(p, ComponentOperator)
			squadBrowser.Rules = browserWorkloadRules()
			return nil
		}); err != nil {
			return err
		}
	} else if err := client.IgnoreNotFound(r.Delete(ctx, squadBrowser)); err != nil {
		return err
	}

	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = labelsFor(p, ComponentOperator)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      skquadOperatorName(p),
			Namespace: p.Namespace,
		}}
		return nil
	}); err != nil {
		return err
	}

	workspace := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: agentWorkspaceExecRole}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, workspace, func() error {
		workspace.Labels = labelsFor(p, ComponentApiServer)
		workspace.Rules = agentWorkspaceRules()
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureOperatorDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.Operator

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: skquadOperatorName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentOperator)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentOperator)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentOperator)
		dep.Spec.Template.Spec.ServiceAccountName = skquadOperatorName(p)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "manager",
			Image:           componentImage(p, repoOperator, spec.ComponentSpec),
			ImagePullPolicy: pullPolicy(componentImage(p, repoOperator, spec.ComponentSpec)),
			Args: []string{
				"--leader-elect=false",
				"--metrics-bind-address=0",
				"--health-probe-bind-address=:8081",
			},
			Ports: []corev1.ContainerPort{{
				Name:          "health",
				ContainerPort: 8081,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env:       skquadOperatorEnv(p),
			Resources: withMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/healthz", "health"),
				InitialDelaySeconds: 15,
				PeriodSeconds:       20,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/readyz", "health"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func skquadOperatorEnv(p *platformv1alpha1.SkquadPlatform) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "SKQUAD_NAMESPACE", Value: p.Namespace},
		{Name: "SKQUAD_API_SERVER_SERVICE_ACCOUNT_NAME", Value: apiServerName(p)},
		{Name: "SKQUAD_AGENT_IMAGE", Value: componentImage(p, repoAgentRuntime, platformv1alpha1.ComponentSpec{})},
		{Name: envControlPlaneURL, Value: apiServerURL(p)},
		{Name: "SKQUAD_EMBEDDER_NAMESPACE", Value: p.Namespace},
	}
	if browserServiceEnabled(p) {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_BROWSER_NAMESPACE", Value: browserNamespaceName(p)},
			corev1.EnvVar{Name: "SKQUAD_BROWSER_NAME_PREFIX", Value: "browser-"},
			corev1.EnvVar{Name: "SKQUAD_BROWSER_PER_AGENT_NAMESPACE", Value: "browser"},
			corev1.EnvVar{Name: "SKQUAD_OPERATOR_SERVICE_ACCOUNT_NAME", Value: skquadOperatorName(p)},
		)
	}
	if agentEgressEnabled(p) {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_URL", Value: httpProxyURL(p)},
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_NAMESPACE", Value: egressNamespaceName(p)},
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_POD_LABELS", Value: httpProxyPodLabelsJSON(p)},
		)
	}
	return env
}

func httpProxyPodLabelsJSON(p *platformv1alpha1.SkquadPlatform) string {
	labels, _ := json.Marshal(selectorFor(p, ComponentHTTPProxy))
	return string(labels)
}

func skquadOperatorRules(p *platformv1alpha1.SkquadPlatform) []rbacv1.PolicyRule {
	bindable := []string{agentWorkspaceExecRole}
	if browserServiceEnabled(p) {
		bindable = append(bindable, squadBrowserClusterRoleName(p))
	}
	return []rbacv1.PolicyRule{
		{
			APIGroups: []string{"skquad.io"},
			Resources: []string{"squads", "agents"},
			Verbs:     []string{"get", "list", "watch", "patch", "update"},
		},
		{
			APIGroups: []string{"skquad.io"},
			Resources: []string{"squads/status", "agents/status"},
			Verbs:     []string{"get", "patch", "update"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"namespaces"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"nodes"},
			Verbs:     []string{"get", "list", "watch"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"configmaps", "secrets", "services", "serviceaccounts", "persistentvolumeclaims"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"get", "list", "watch", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"events"},
			Verbs:     []string{"create", "patch"},
		},
		{
			APIGroups: []string{"apps"},
			Resources: []string{"deployments", "statefulsets"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{"networking.k8s.io"},
			Resources: []string{"networkpolicies"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"resourcequotas"},
			Verbs:     []string{"create"},
		},
		{
			APIGroups:     []string{""},
			Resources:     []string{"resourcequotas"},
			ResourceNames: []string{squadQuotaName},
			Verbs:         []string{"get", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{"rbac.authorization.k8s.io"},
			Resources: []string{"roles", "rolebindings"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups:     []string{"rbac.authorization.k8s.io"},
			Resources:     []string{"clusterroles"},
			ResourceNames: bindable,
			Verbs:         []string{"get", "bind"},
		},
	}
}

func agentWorkspaceRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"get", "list", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"pods/exec"},
			Verbs:     []string{"get", "create"},
		},
	}
}
