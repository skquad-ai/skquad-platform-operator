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

package toolplane

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	defaultCanaryReplicas = int32(2)
	defaultCanaryDrain    = int32(15)

	canaryPortHTTP  = 80
	canaryPortHTTPS = 443
)

func (r reconciler) reconcileFenceCanary(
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

func fenceCanaryProbeTargets(p *platformv1alpha1.SkquadPlatform) string {
	host := fmt.Sprintf("%s.%s.svc", platform.FenceCanaryName(p), p.Namespace)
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

func (r reconciler) ensureFenceCanaryService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.FenceCanaryName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentFenceCanary)
		svc.Spec.ClusterIP = corev1.ClusterIPNone
		svc.Spec.PublishNotReadyAddresses = false
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentFenceCanary)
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

func (r reconciler) ensureFenceCanaryPolicy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.FenceCanaryName(p) + "-ingress", Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, policy, func() error {
		policy.Labels = platform.LabelsFor(p, platform.ComponentFenceCanary)
		policy.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentFenceCanary)}
		policy.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(canaryPortHTTP))},
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(canaryPortHTTPS))},
			},
		}}
		return controllerutil.SetControllerReference(p, policy, r.Scheme)
	})
	return err
}

func (r reconciler) ensureFenceCanaryBudget(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	name := platform.FenceCanaryName(p)
	budget := &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace},
	}

	if canaryReplicas(p) < 2 {
		err := r.Delete(ctx, budget)
		return client.IgnoreNotFound(err)
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, budget, func() error {
		budget.Labels = platform.LabelsFor(p, platform.ComponentFenceCanary)
		budget.Spec.MaxUnavailable = ptr.To(intstr.FromInt32(1))
		budget.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentFenceCanary)}
		return controllerutil.SetControllerReference(p, budget, r.Scheme)
	})
	return err
}

func (r reconciler) ensureFenceCanaryDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	drain := canaryDrain(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.FenceCanaryName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentFenceCanary)
		dep.Spec.Replicas = ptr.To(canaryReplicas(p))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentFenceCanary)}
		dep.Spec.Strategy = appsv1.DeploymentStrategy{
			Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxUnavailable: ptr.To(intstr.FromInt32(0)),
				MaxSurge:       ptr.To(intstr.FromInt32(1)),
			},
		}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentFenceCanary)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
		dep.Spec.Template.Spec.EnableServiceLinks = ptr.To(false)
		dep.Spec.Template.Spec.TerminationGracePeriodSeconds = ptr.To(int64(drain) + 10)
		dep.Spec.Template.Spec.NodeSelector = p.Spec.Components.ToolGateway.NodeSelector
		dep.Spec.Template.Spec.Tolerations = p.Spec.Components.ToolGateway.Tolerations
		dep.Spec.Template.Spec.Affinity = &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey:   "kubernetes.io/hostname",
						LabelSelector: &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentFenceCanary)},
					},
				}},
			},
		}
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(65532)),
			RunAsGroup:     ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			Sysctls: []corev1.Sysctl{{
				Name:  "net.ipv4.ip_unprivileged_port_start",
				Value: "0",
			}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "fence-canary",
			Image:           platform.ComponentImage(p, platform.RepoToolGateway, p.Spec.Components.ToolGateway.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoToolGateway, p.Spec.Components.ToolGateway.ComponentSpec)),
			Command:         []string{"skquad-fence-canary"},
			Env: []corev1.EnvVar{
				{Name: "SKQUAD_FENCE_CANARY_DRAIN", Value: fmt.Sprintf("%ds", drain)},
			},
			Ports: []corev1.ContainerPort{
				{Name: "canary-80", ContainerPort: canaryPortHTTP, Protocol: corev1.ProtocolTCP},
				{Name: "canary-443", ContainerPort: canaryPortHTTPS, Protocol: corev1.ProtocolTCP},
			},
			Resources: platform.WithMemoryDefaults(corev1.ResourceRequirements{}, "32Mi", "128Mi"),
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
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

	return components.DeploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}
