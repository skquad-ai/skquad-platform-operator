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
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	defaultCanaryReplicas = int32(2)
	defaultCanaryDrain    = int32(15)

	// The canary listens on the two ports the fence is supposed to close.
	canaryPortHTTP  = 80
	canaryPortHTTPS = 443
)

// reconcileFenceCanary brings up the target that proves the gateway's
// egress fence.
//
// The canary is a listener the gateway must NOT be able to reach. Its pod
// IP sits in the pod CIDR, and no rule in the gateway's egress policy
// names it, so the only rule that could let the gateway reach it on 80 or
// 443 is the blanket 0.0.0.0/0 allow, and only if the cluster CIDRs failed
// to carve the pod range out. A blocked dial therefore proves the carve-out
// is real, without the operator having to know the cluster's topology.
func (r *SkquadPlatformReconciler) reconcileFenceCanary(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if err := r.ensureFenceCanaryService(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureFenceCanaryPolicy(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureFenceCanaryBudget(ctx, p); err != nil {
		return false, err
	}
	return r.ensureFenceCanaryDeployment(ctx, p)
}

// fenceCanaryProbeTargets is what the gateway dials. Both ports are
// listed: the fence has to close 80 and 443, and confirming only one of
// them would leave the other unproven. The gateway parses this strictly
// and exits on a bare hostname, so the ports are not optional.
func fenceCanaryProbeTargets(p *platformv1alpha1.SkquadPlatform) string {
	host := fmt.Sprintf("%s.%s.svc", fenceCanaryName(p), p.Namespace)
	return fmt.Sprintf("%s:%d,%s:%d", host, canaryPortHTTP, host, canaryPortHTTPS)
}

func canaryReplicas(p *platformv1alpha1.SkquadPlatform) int32 {
	if v := p.Spec.Components.ToolGateway.FenceCanary.Replicas; v != nil {
		return *v
	}
	return defaultCanaryReplicas
}

func canaryDrain(p *platformv1alpha1.SkquadPlatform) int32 {
	if v := p.Spec.Components.ToolGateway.FenceCanary.DrainSeconds; v != nil {
		return *v
	}
	return defaultCanaryDrain
}

// ensureFenceCanaryService keeps the canary headless on purpose. A
// ClusterIP would put kube-proxy in the path, and kube-proxy's REJECT for a
// Service with no ready endpoints looks exactly like a connection the fence
// blocked. The probe would then report a fence that was never there.
func (r *SkquadPlatformReconciler) ensureFenceCanaryService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: fenceCanaryName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentFenceCanary)
		svc.Spec.ClusterIP = corev1.ClusterIPNone
		// DNS answers with ready pods only, so a canary that is not
		// serving drops out of the answer instead of being dialled.
		svc.Spec.PublishNotReadyAddresses = false
		svc.Spec.Selector = selectorFor(p, ComponentFenceCanary)
		svc.Spec.Ports = []corev1.ServicePort{
			{
				Name:       "canary-80",
				Port:       canaryPortHTTP,
				TargetPort: intstr.FromString("canary-80"),
				Protocol:   corev1.ProtocolTCP,
			},
			{
				Name:       "canary-443",
				Port:       canaryPortHTTPS,
				TargetPort: intstr.FromString("canary-443"),
				Protocol:   corev1.ProtocolTCP,
			},
		}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

// ensureFenceCanaryPolicy opens the canary to every source. That looks
// backwards for a security component and is the point: if a namespace
// default-deny ingress policy were what stopped the gateway, the probe
// would read "blocked" while the egress fence did nothing at all. This
// rule removes that explanation, so a blocked dial can only be the fence.
func (r *SkquadPlatformReconciler) ensureFenceCanaryPolicy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: fenceCanaryName(p) + "-ingress", Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, policy, func() error {
		policy.Labels = labelsFor(p, ComponentFenceCanary)
		policy.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentFenceCanary)}
		policy.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		// No From: every source. NetworkPolicies are additive, so this
		// opens the two canary ports and nothing else.
		policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(canaryPortHTTP))},
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(canaryPortHTTPS))},
			},
		}}
		return controllerutil.SetControllerReference(p, policy, r.Scheme)
	})
	return err
}

// ensureFenceCanaryBudget stops a node drain taking every canary at once.
// With no canary resolving, the gateway's probe is inconclusive and the
// gateway goes NotReady, which stops every tool call on the platform.
func (r *SkquadPlatformReconciler) ensureFenceCanaryBudget(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := fenceCanaryName(p)
	budget := &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace},
	}

	// A budget over a single replica would block node drains entirely.
	if canaryReplicas(p) < 2 {
		err := r.Delete(ctx, budget)
		return client.IgnoreNotFound(err)
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, budget, func() error {
		budget.Labels = labelsFor(p, ComponentFenceCanary)
		budget.Spec.MaxUnavailable = ptrTo(intstr.FromInt32(1))
		budget.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentFenceCanary)}
		return controllerutil.SetControllerReference(p, budget, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureFenceCanaryDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	drain := canaryDrain(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: fenceCanaryName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentFenceCanary)
		dep.Spec.Replicas = ptrTo(canaryReplicas(p))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentFenceCanary)}
		// Bring the replacement up before the old pod goes, so DNS keeps
		// pointing at a live canary through a rollout.
		dep.Spec.Strategy = appsv1.DeploymentStrategy{
			Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxUnavailable: ptrTo(intstr.FromInt32(0)),
				MaxSurge:       ptrTo(intstr.FromInt32(1)),
			},
		}
		dep.Spec.Template.Labels = labelsFor(p, ComponentFenceCanary)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.EnableServiceLinks = ptrTo(false)
		// Longer than the drain, so the drain finishes before SIGKILL. A
		// canary killed mid-drain refuses connections, which reads as a
		// working fence whether or not there is one.
		dep.Spec.Template.Spec.TerminationGracePeriodSeconds = ptrTo(int64(drain) + 10)
		dep.Spec.Template.Spec.NodeSelector = p.Spec.Components.ToolGateway.NodeSelector
		dep.Spec.Template.Spec.Tolerations = p.Spec.Components.ToolGateway.Tolerations
		// Soft spread: one node going away should not take every canary,
		// but scheduling must never block on it.
		dep.Spec.Template.Spec.Affinity = &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey:   "kubernetes.io/hostname",
						LabelSelector: &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentFenceCanary)},
					},
				}},
			},
		}
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptrTo(true),
			RunAsUser:      ptrTo(int64(65532)),
			RunAsGroup:     ptrTo(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			// Lets a non-root process bind 80 and 443 without
			// NET_BIND_SERVICE. Namespaced and safe: it affects this pod's
			// network namespace only.
			Sysctls: []corev1.Sysctl{{
				Name:  "net.ipv4.ip_unprivileged_port_start",
				Value: "0",
			}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name: "fence-canary",
			// Shipped in the tool-gateway image, so there is no second
			// image to pin or mirror.
			Image:           componentImage(p, repoToolGateway, p.Spec.Components.ToolGateway.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{"skquad-fence-canary"},
			Env: []corev1.EnvVar{
				{Name: "SKQUAD_FENCE_CANARY_DRAIN", Value: fmt.Sprintf("%ds", drain)},
			},
			Ports: []corev1.ContainerPort{
				{Name: "canary-80", ContainerPort: canaryPortHTTP, Protocol: corev1.ProtocolTCP},
				{Name: "canary-443", ContainerPort: canaryPortHTTPS, Protocol: corev1.ProtocolTCP},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptrTo(false),
				ReadOnlyRootFilesystem:   ptrTo(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("canary-80")},
				},
				PeriodSeconds:    5,
				TimeoutSeconds:   2,
				FailureThreshold: 2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("canary-80")},
				},
				PeriodSeconds:    20,
				TimeoutSeconds:   2,
				FailureThreshold: 3,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	var live appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKeyFromObject(dep), &live); err != nil {
		return false, err
	}
	return deploymentReady(&live), nil
}
