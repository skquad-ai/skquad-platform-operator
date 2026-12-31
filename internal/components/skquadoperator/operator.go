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

package skquadoperator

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
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const AgentWorkspaceExecRole = "skquad-api-agent-workspace-exec"

const SquadQuotaName = "skquad-squad-quota"

func (r reconciler) reconcileSkquadOperator(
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

func (r reconciler) ensureOperatorServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return components.EnsureServiceAccount(ctx, r.Runtime, p, platform.SkquadOperatorName(p), platform.ComponentOperator)
}

func (r reconciler) ensureOperatorRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := platform.SkquadOperatorClusterRoleName(p)

	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		role.Rules = Rules(p)
		return nil
	}); err != nil {
		return err
	}

	squadBrowser := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: platform.SquadBrowserClusterRoleName(p)}}
	if platform.BrowserServiceEnabled(p) {
		if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, squadBrowser, func() error {
			squadBrowser.Labels = platform.LabelsFor(p, platform.ComponentOperator)
			squadBrowser.Rules = components.BrowserWorkloadRules()
			return nil
		}); err != nil {
			return err
		}
	} else if err := client.IgnoreNotFound(r.Delete(ctx, squadBrowser)); err != nil {
		return err
	}

	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.SkquadOperatorName(p),
			Namespace: p.Namespace,
		}}
		return nil
	}); err != nil {
		return err
	}

	workspace := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: AgentWorkspaceExecRole}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, workspace, func() error {
		workspace.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		workspace.Rules = AgentWorkspaceRules()
		return nil
	})
	return err
}

func (r reconciler) ensureOperatorDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.Operator

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.SkquadOperatorName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		dep.Spec.Replicas = components.ReplicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentOperator)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		dep.Spec.Template.Spec.ServiceAccountName = platform.SkquadOperatorName(p)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "manager",
			Image:           platform.ComponentImage(p, platform.RepoOperator, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoOperator, spec.ComponentSpec)),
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
			Resources: platform.WithMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "health"),
				InitialDelaySeconds: 15,
				PeriodSeconds:       20,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/readyz", "health"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return components.DeploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func skquadOperatorEnv(p *platformv1alpha1.SkquadPlatform) []corev1.EnvVar {
	env := []corev1.EnvVar{
		{Name: "SKQUAD_NAMESPACE", Value: p.Namespace},
		{Name: "SKQUAD_API_SERVER_SERVICE_ACCOUNT_NAME", Value: platform.ApiServerName(p)},
		{Name: "SKQUAD_AGENT_IMAGE", Value: platform.ComponentImage(p, platform.RepoAgentRuntime, platformv1alpha1.ComponentSpec{})},
		{Name: platform.EnvControlPlaneURL, Value: platform.ApiServerURL(p)},
		{Name: "SKQUAD_EMBEDDER_NAMESPACE", Value: p.Namespace},
	}
	if !platform.NetworkIsolated(p) {
		env = append(env, corev1.EnvVar{Name: "SKQUAD_NETPOL_GUARD_ENABLED", Value: "false"})
	}
	if platform.BrowserServiceEnabled(p) {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_BROWSER_NAMESPACE", Value: platform.BrowserNamespaceName(p)},
			corev1.EnvVar{Name: "SKQUAD_BROWSER_NAME_PREFIX", Value: "browser-"},
			corev1.EnvVar{Name: "SKQUAD_BROWSER_PER_AGENT_NAMESPACE", Value: "browser"},
			corev1.EnvVar{Name: "SKQUAD_OPERATOR_SERVICE_ACCOUNT_NAME", Value: platform.SkquadOperatorName(p)},
		)
	}
	if platform.AgentEgressEnabled(p) {
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_URL", Value: platform.HTTPProxyURL(p)},
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_NAMESPACE", Value: platform.EgressNamespaceName(p)},
			corev1.EnvVar{Name: "SKQUAD_AGENT_EGRESS_PROXY_POD_LABELS", Value: httpProxyPodLabelsJSON(p)},
		)
	}
	return env
}

func httpProxyPodLabelsJSON(p *platformv1alpha1.SkquadPlatform) string {
	labels, _ := json.Marshal(platform.SelectorFor(p, platform.ComponentHTTPProxy))
	return string(labels)
}

func Rules(p *platformv1alpha1.SkquadPlatform) []rbacv1.PolicyRule {
	bindable := []string{AgentWorkspaceExecRole}
	if platform.BrowserServiceEnabled(p) {
		bindable = append(bindable, platform.SquadBrowserClusterRoleName(p))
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
			ResourceNames: []string{SquadQuotaName},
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

func AgentWorkspaceRules() []rbacv1.PolicyRule {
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
