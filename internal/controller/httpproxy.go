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
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const httpProxyPort = 8888

var privateCIDRs = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16",
}

func (r *SkquadPlatformReconciler) reconcileHTTPProxy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	ns := egressNamespaceName(p)
	if err := r.ensureQuarantineNamespace(ctx, p, ns, ComponentHTTPProxy); err != nil {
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

func (r *SkquadPlatformReconciler) ensureHTTPProxyServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p), Namespace: egressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = labelsFor(p, ComponentHTTPProxy)
		sa.AutomountServiceAccountToken = ptrTo(false)
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyCallers(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: httpProxyCallersName(p)}}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: httpProxyCallersName(p)}}

	if !agentEgressEnabled(p) {
		if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
			return err
		}
		return client.IgnoreNotFound(r.Delete(ctx, role))
	}

	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentHTTPProxy)
		role.Rules = httpProxyCallersRules()
		return nil
	}); err != nil {
		return err
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = labelsFor(p, ComponentHTTPProxy)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     httpProxyCallersName(p),
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      httpProxyName(p),
			Namespace: egressNamespaceName(p),
		}}
		return nil
	})
	return err
}

func httpProxyCallersRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}},
		{APIGroups: []string{"skquad.io"}, Resources: []string{"squads"}, Verbs: []string{"get", "list", "watch"}},
	}
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := egressNamespaceName(p)

	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p) + "-default-deny", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, deny, func() error {
		deny.Labels = labelsFor(p, ComponentHTTPProxy)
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
				MatchLabels: map[string]string{"kubernetes.io/metadata.name": browserNamespaceName(p)},
			},
			PodSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"app.kubernetes.io/component": ComponentBrowserService},
			},
		}},
		Ports: []networkingv1.NetworkPolicyPort{
			{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(httpProxyPort))},
		},
	}}
	if agentEgressEnabled(p) {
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
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(httpProxyPort))},
			},
		})
	}
	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p) + "-ingress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = labelsFor(p, ComponentHTTPProxy)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentHTTPProxy)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		ingress.Spec.Ingress = ingressRules
		return nil
	}); err != nil {
		return err
	}

	except := append(append([]string{}, privateCIDRs...), clusterCIDRs(p)...)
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
				{Protocol: ptrTo(corev1.ProtocolUDP), Port: ptrTo(intstr.FromInt32(53))},
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(53))},
			},
		},
		{
			To: []networkingv1.NetworkPolicyPeer{{
				IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: except},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(80))},
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(443))},
			},
		},
	}
	if agentEgressEnabled(p) {
		for _, cidr := range clusterCIDRs(p) {
			egressRules = append(egressRules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: cidr}}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(6443))},
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(443))},
				},
			})
		}
	}
	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p) + "-egress", Namespace: ns},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = labelsFor(p, ComponentHTTPProxy)
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentHTTPProxy)}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		egress.Spec.Egress = egressRules
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p), Namespace: egressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentHTTPProxy)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentHTTPProxy)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "proxy",
			Port:       httpProxyPort,
			TargetPort: intstr.FromString("proxy"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyBudget(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	budget := &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p), Namespace: egressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, budget, func() error {
		budget.Labels = labelsFor(p, ComponentHTTPProxy)
		budget.Spec.MaxUnavailable = ptrTo(intstr.FromInt32(1))
		budget.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentHTTPProxy)}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyAutoscaler(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	hpa := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p), Namespace: egressNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, hpa, func() error {
		hpa.Labels = labelsFor(p, ComponentHTTPProxy)
		hpa.Spec.ScaleTargetRef = autoscalingv2.CrossVersionObjectReference{
			APIVersion: "apps/v1", Kind: "Deployment", Name: httpProxyName(p),
		}
		hpa.Spec.MinReplicas = ptrTo(int32(2))
		hpa.Spec.MaxReplicas = 6
		hpa.Spec.Metrics = []autoscalingv2.MetricSpec{{
			Type: autoscalingv2.ResourceMetricSourceType,
			Resource: &autoscalingv2.ResourceMetricSource{
				Name: corev1.ResourceCPU,
				Target: autoscalingv2.MetricTarget{
					Type:               autoscalingv2.UtilizationMetricType,
					AverageUtilization: ptrTo(int32(70)),
				},
			},
		}}
		hpa.Spec.Behavior = &autoscalingv2.HorizontalPodAutoscalerBehavior{
			ScaleDown: &autoscalingv2.HPAScalingRules{
				StabilizationWindowSeconds: ptrTo(int32(300)),
				Policies: []autoscalingv2.HPAScalingPolicy{{
					Type: autoscalingv2.PodsScalingPolicy, Value: 1, PeriodSeconds: 300,
				}},
			},
		}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureHTTPProxyDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.AgentEgress
	image := componentImage(p, repoHTTPProxy, spec.ComponentSpec)
	callerRules := "off"
	if agentEgressEnabled(p) {
		callerRules = "on"
	}

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: httpProxyName(p), Namespace: egressNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentHTTPProxy)
		dep.Spec.RevisionHistoryLimit = ptrTo(int32(3))
		dep.Spec.Strategy = appsv1.DeploymentStrategy{
			Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxUnavailable: ptrTo(intstr.FromInt32(0)),
				MaxSurge:       ptrTo(intstr.FromInt32(1)),
			},
		}
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentHTTPProxy)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentHTTPProxy)
		dep.Spec.Template.Spec.ServiceAccountName = httpProxyName(p)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(agentEgressEnabled(p))
		dep.Spec.Template.Spec.EnableServiceLinks = ptrTo(false)
		dep.Spec.Template.Spec.TerminationGracePeriodSeconds = ptrTo(int64(40))
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptrTo(true),
			RunAsUser:      ptrTo(int64(65532)),
			RunAsGroup:     ptrTo(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.Affinity = &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey: "kubernetes.io/hostname",
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: selectorFor(p, ComponentHTTPProxy),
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
			ImagePullPolicy: pullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "proxy", ContainerPort: httpProxyPort, Protocol: corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "PORT", Value: "8888"},
				{Name: "CALLER_RULES", Value: callerRules},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptrTo(false),
				ReadOnlyRootFilesystem:   ptrTo(true),
				RunAsNonRoot:             ptrTo(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/readyz", "proxy"),
				PeriodSeconds:    5,
				TimeoutSeconds:   3,
				FailureThreshold: 2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/healthz", "proxy"),
				PeriodSeconds:    15,
				TimeoutSeconds:   3,
				FailureThreshold: 3,
			},
			Lifecycle: &corev1.Lifecycle{
				PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: 3}},
			},
			Resources: withMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return deploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: httpProxyName(p), Namespace: egressNamespaceName(p),
	})
}

func (r *SkquadPlatformReconciler) removeHTTPProxy(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: httpProxyCallersName(p)}}
	if err := client.IgnoreNotFound(r.Delete(ctx, binding)); err != nil {
		return err
	}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: httpProxyCallersName(p)}}
	if err := client.IgnoreNotFound(r.Delete(ctx, role)); err != nil {
		return err
	}
	return r.deleteQuarantineNamespace(ctx, egressNamespaceName(p))
}
