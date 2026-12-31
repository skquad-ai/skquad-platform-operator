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

package httpproxy

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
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

var privateCIDRs = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16",
}

func (r reconciler) reconcileHTTPProxy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	ns := platform.EgressNamespaceName(p)
	if err := components.EnsureQuarantineNamespace(ctx, r.Runtime, p, ns, platform.ComponentHTTPProxy); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyServiceAccount(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyCallers(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyPolicies(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyService(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyBudget(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureHTTPProxyAutoscaler(ctx, p); err != nil {
		return false, err
	}
	return r.ensureHTTPProxyDeployment(ctx, p)
}

func (r reconciler) ensureHTTPProxyServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		sa.AutomountServiceAccountToken = ptr.To(false)
		return nil
	})
	return err
}

func (r reconciler) ensureHTTPProxyCallers(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyCallersName(p)}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyCallersName(p)}}

	if !platform.AgentEgressEnabled(p) {
		if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
			return err
		}
		return client.IgnoreNotFound(r.Delete(ctx, role))
	}

	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		role.Rules = CallersRules()
		return nil
	}); err != nil {
		return err
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     platform.HTTPProxyCallersName(p),
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.HTTPProxyName(p),
			Namespace: platform.EgressNamespaceName(p),
		}}
		return nil
	})
	return err
}

func CallersRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}},
		{APIGroups: []string{"skquad.io"}, Resources: []string{"squads"}, Verbs: []string{"get", "list", "watch"}},
	}
}

func (r reconciler) ensureHTTPProxyPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := platform.EgressNamespaceName(p)

	if !platform.NetworkPoliciesCreated(p) {
		return components.DeletePolicies(ctx, r.Runtime, ns,
			platform.HTTPProxyName(p)+"-default-deny",
			platform.HTTPProxyName(p)+"-ingress",
			platform.HTTPProxyName(p)+"-egress")
	}

	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p) + "-default-deny", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, deny, func() error {
		deny.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		deny.Spec.PodSelector = metav1.LabelSelector{}
		deny.Spec.PolicyTypes = []networkingv1.PolicyType{
			networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress,
		}
		return nil
	}); err != nil {
		return err
	}

	ingressRules := []networkingv1.NetworkPolicyIngressRule{{
		From: []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"kubernetes.io/metadata.name": platform.BrowserNamespaceName(p)},
			},
			PodSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentBrowserService},
			},
		}},
		Ports: []networkingv1.NetworkPolicyPort{
			{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.HTTPProxyPort))},
		},
	}}
	if platform.AgentEgressEnabled(p) {
		ingressRules = append(ingressRules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchExpressions: []metav1.LabelSelectorRequirement{{
						Key: "skquad.io/squad-id", Operator: metav1.LabelSelectorOpExists,
					}},
				},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/name": "skquad-agent"},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.HTTPProxyPort))},
			},
		})
	}
	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p) + "-ingress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentHTTPProxy)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		ingress.Spec.Ingress = ingressRules
		return nil
	}); err != nil {
		return err
	}

	except := append(append([]string{}, privateCIDRs...), platform.ClusterCIDRs(p)...)
	egressRules := []networkingv1.NetworkPolicyEgressRule{
		{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"},
				},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"k8s-app": "kube-dns"},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolUDP), Port: ptr.To(intstr.FromInt32(53))},
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(53))},
			},
		},
		{
			To: []networkingv1.NetworkPolicyPeer{{
				IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: except},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(80))},
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(443))},
			},
		},
	}
	if platform.AgentEgressEnabled(p) {
		for _, cidr := range platform.ClusterCIDRs(p) {
			egressRules = append(egressRules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: cidr}}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(6443))},
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(443))},
				},
			})
		}
	}
	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p) + "-egress", Namespace: ns},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentHTTPProxy)}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		egress.Spec.Egress = egressRules
		return nil
	})
	return err
}

func (r reconciler) ensureHTTPProxyService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentHTTPProxy)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "proxy",
			Port:       platform.HTTPProxyPort,
			TargetPort: intstr.FromString("proxy"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func (r reconciler) ensureHTTPProxyBudget(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	budget := &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, budget, func() error {
		budget.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		budget.Spec.MaxUnavailable = ptr.To(intstr.FromInt32(1))
		budget.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentHTTPProxy)}
		return nil
	})
	return err
}

func (r reconciler) ensureHTTPProxyAutoscaler(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	hpa := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, hpa, func() error {
		hpa.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		hpa.Spec.ScaleTargetRef = autoscalingv2.CrossVersionObjectReference{
			APIVersion: "apps/v1", Kind: "Deployment", Name: platform.HTTPProxyName(p),
		}
		hpa.Spec.MinReplicas = ptr.To(int32(2))
		hpa.Spec.MaxReplicas = 6
		hpa.Spec.Metrics = []autoscalingv2.MetricSpec{{
			Type: autoscalingv2.ResourceMetricSourceType,
			Resource: &autoscalingv2.ResourceMetricSource{
				Name: corev1.ResourceCPU,
				Target: autoscalingv2.MetricTarget{
					Type:               autoscalingv2.UtilizationMetricType,
					AverageUtilization: ptr.To(int32(70)),
				},
			},
		}}
		hpa.Spec.Behavior = &autoscalingv2.HorizontalPodAutoscalerBehavior{
			ScaleDown: &autoscalingv2.HPAScalingRules{
				StabilizationWindowSeconds: ptr.To(int32(300)),
				Policies: []autoscalingv2.HPAScalingPolicy{{
					Type: autoscalingv2.PodsScalingPolicy, Value: 1, PeriodSeconds: 300,
				}},
			},
		}
		return nil
	})
	return err
}

func (r reconciler) ensureHTTPProxyDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.AgentEgress
	image := platform.ComponentImage(p, platform.RepoHTTPProxy, spec.ComponentSpec)
	callerRules := "off"
	if platform.AgentEgressEnabled(p) {
		callerRules = "on"
	}

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		dep.Spec.RevisionHistoryLimit = ptr.To(int32(3))
		dep.Spec.Strategy = appsv1.DeploymentStrategy{
			Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxUnavailable: ptr.To(intstr.FromInt32(0)),
				MaxSurge:       ptr.To(intstr.FromInt32(1)),
			},
		}
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentHTTPProxy)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentHTTPProxy)
		dep.Spec.Template.Spec.ServiceAccountName = platform.HTTPProxyName(p)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(platform.AgentEgressEnabled(p))
		dep.Spec.Template.Spec.EnableServiceLinks = ptr.To(false)
		dep.Spec.Template.Spec.TerminationGracePeriodSeconds = ptr.To(int64(40))
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(65532)),
			RunAsGroup:     ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.Affinity = &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey: "kubernetes.io/hostname",
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: platform.SelectorFor(p, platform.ComponentHTTPProxy),
						},
					},
				}},
			},
		}
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "http-proxy",
			Image:           image,
			ImagePullPolicy: platform.PullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "proxy", ContainerPort: platform.HTTPProxyPort, Protocol: corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "PORT", Value: "8888"},
				{Name: "CALLER_RULES", Value: callerRules},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				RunAsNonRoot:             ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/readyz", "proxy"),
				PeriodSeconds:    5,
				TimeoutSeconds:   3,
				FailureThreshold: 2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/healthz", "proxy"),
				PeriodSeconds:    15,
				TimeoutSeconds:   3,
				FailureThreshold: 3,
			},
			Lifecycle: &corev1.Lifecycle{
				PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: 3}},
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return components.DeploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: platform.HTTPProxyName(p), Namespace: platform.EgressNamespaceName(p),
	})
}

func (r reconciler) removeHTTPProxy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyCallersName(p)}}
	if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
		return err
	}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: platform.HTTPProxyCallersName(p)}}
	if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
		return err
	}
	return components.DeleteQuarantineNamespace(ctx, r.Runtime, platform.EgressNamespaceName(p))
}
