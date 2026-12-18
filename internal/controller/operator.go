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

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// agentWorkspaceExecRole is the rights the api-server holds inside each
// squad namespace: find agent pods, exec into them for the workspace
// explorer, and delete them for Restart Agent. The name is fixed because
// the skquad operator refers to it by that name when it binds the role in
// a namespace it has just created.
//
// Being fixed means two platforms in one cluster share it. It carries no
// subjects of its own, so on its own it grants nobody anything, and the
// bindings that do grant are per-namespace and owned by the operator.
const agentWorkspaceExecRole = "skquad-api-agent-workspace-exec"

// reconcileSkquadOperator runs the component that turns Squad and Agent
// CRs into running workloads. It has no Enabled switch: a platform without
// it installs cleanly and then runs no agents, which is not a platform
// anybody wanted.
//
// It needs the skquad.io CRDs to be present. Those are upstream's, not
// this operator's, so they are installed alongside this operator rather
// than by it.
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
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: skquadOperatorName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = labelsFor(p, ComponentOperator)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

// ensureOperatorRBAC grants the skquad operator what it needs across the
// cluster. This is the widest grant on the platform, and it is wide
// because the job is: it creates a namespace per squad and builds the
// agent workloads, Services, policies and bindings inside it.
func (r *SkquadPlatformReconciler) ensureOperatorRBAC(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := skquadOperatorClusterRoleName(p)

	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentOperator)
		role.Rules = skquadOperatorRules()
		return nil
	}); err != nil {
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

	// The role the operator binds into each squad namespace for the
	// api-server. Fixed name, no subjects.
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
		dep.Spec.Replicas = replicasOr(spec.Replicas, 1)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentOperator)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentOperator)
		dep.Spec.Template.Spec.ServiceAccountName = skquadOperatorName(p)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "manager",
			Image:           componentImage(p, repoOperator, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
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
			Env: []corev1.EnvVar{
				// Pins where the operator looks for the override
				// ConfigMaps the control plane writes, so a platform in a
				// non-default namespace stays consistent.
				{Name: "SKQUAD_NAMESPACE", Value: p.Namespace},
				{Name: "SKQUAD_API_SERVER_SERVICE_ACCOUNT_NAME", Value: apiServerName(p)},
				{Name: "SKQUAD_AGENT_IMAGE", Value: componentImage(p, repoAgentRuntime, platformv1alpha1.ComponentSpec{})},
				{Name: "SKQUAD_CONTROL_PLANE_URL", Value: apiServerURL(p)},
				{Name: "SKQUAD_EMBEDDER_NAMESPACE", Value: p.Namespace},
			},
			Resources: spec.Resources,
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        httpProbeOn("/healthz", "health"),
				InitialDelaySeconds: 15,
				PeriodSeconds:       20,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        httpProbeOn("/readyz", "health"),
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

// skquadOperatorRules is what the operator grants the skquad operator, the
// component that turns Squad and Agent CRs into workloads.
//
// Kubernetes refuses to let a controller grant rights it does not itself
// hold, so every rule here must also appear in this operator's own
// ClusterRole -- see the rbac markers on Reconcile, and the test that
// holds the two together.
func skquadOperatorRules() []rbacv1.PolicyRule {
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
			// One namespace per squad, created and torn down with it.
			APIGroups: []string{""},
			Resources: []string{"namespaces"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			// GPU placement for the embedder reads node labels.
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
			// Agent namespaces are default-deny; the operator writes
			// the policies that give an agent its only route out.
			APIGroups: []string{"networking.k8s.io"},
			Resources: []string{"networkpolicies"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			APIGroups: []string{"rbac.authorization.k8s.io"},
			Resources: []string{"roles", "rolebindings"},
			Verbs:     []string{"get", "list", "watch", "create", "patch", "update", "delete"},
		},
		{
			// Binding a role is a privilege escalation path, so
			// Kubernetes requires the binder to hold the rights or to
			// hold bind on that exact role. Pinned by name: the
			// operator may hand out this one role and no other.
			APIGroups:     []string{"rbac.authorization.k8s.io"},
			Resources:     []string{"clusterroles"},
			ResourceNames: []string{agentWorkspaceExecRole},
			Verbs:         []string{"get", "bind"},
		},
	}
}

// agentWorkspaceRules is the role bound into each squad namespace so the
// api-server can reach agent pods. Same escalation rule applies.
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
