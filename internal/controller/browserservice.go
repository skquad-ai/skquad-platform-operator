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
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const browserServicePort = 8090
const browserEgressLabel = "skquad.io/browser-egress"

func (r *SkquadPlatformReconciler) reconcileBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	ns := browserNamespaceName(p)
	if err := r.ensureQuarantineNamespace(ctx, p, ns, ComponentBrowserService); err != nil {
		return false, err
	}
	if err := r.ensureInternalToken(ctx, p, browserTokenSecretName(p), ComponentBrowserService, ns); err != nil {
		return false, err
	}
	if err := r.ensureBrowserCustodySecret(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureBrowserPolicies(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureBrowserService(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureApiServerStatusRole(ctx, p, ns, browserServiceName(p)); err != nil {
		return false, err
	}
	if err := r.ensureOperatorBrowserRole(ctx, p); err != nil {
		return false, err
	}
	return r.ensureBrowserDeployment(ctx, p)
}

func browserWorkloadRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"services"},
			Verbs:     []string{"get", "list", "create", "update", "patch", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"get", "list"},
		},
	}
}

func (r *SkquadPlatformReconciler) ensureOperatorBrowserRole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := browserNamespaceName(p)
	name := skquadOperatorName(p) + "-browser"

	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = labelsFor(p, ComponentOperator)
		role.Rules = browserWorkloadRules()
		return nil
	}); err != nil {
		return err
	}

	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = labelsFor(p, ComponentOperator)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      skquadOperatorName(p),
			Namespace: p.Namespace,
		}}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureBrowserCustodySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.ensureSecretOnce(ctx, p, browserMcpCustodySecretName, p.Namespace, ComponentToolGateway, true,
		func() (map[string]string, error) {
			var home corev1.Secret
			key := types.NamespacedName{Name: browserTokenSecretName(p), Namespace: p.Namespace}
			if err := r.Get(ctx, key, &home); err != nil {
				return nil, err
			}
			token := string(home.Data["token"])
			if token == "" {
				return nil, fmt.Errorf("browser internal token secret %s has no token", key.Name)
			}
			return map[string]string{"token": token}, nil
		})
}

func (r *SkquadPlatformReconciler) ensureBrowserPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := browserNamespaceName(p)

	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: browserServiceName(p) + "-default-deny", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, deny, func() error {
		deny.Labels = labelsFor(p, ComponentBrowserService)
		deny.Spec.PodSelector = metav1.LabelSelector{}
		deny.Spec.PolicyTypes = []networkingv1.PolicyType{
			networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress,
		}
		return nil
	}); err != nil {
		return err
	}

	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: browserServiceName(p) + "-ingress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = labelsFor(p, ComponentBrowserService)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentBrowserService)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		ingress.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"kubernetes.io/metadata.name": p.Namespace},
				},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/component": ComponentToolGateway},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(browserServicePort))},
			},
		}}
		return nil
	}); err != nil {
		return err
	}

	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: browserServiceName(p) + "-egress-via-proxy", Namespace: ns},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = labelsFor(p, ComponentBrowserService)
		selector := map[string]string{}
		for k, v := range selectorFor(p, ComponentBrowserService) {
			selector[k] = v
		}
		selector[browserEgressLabel] = "proxy"
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selector}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		egress.Spec.Egress = []networkingv1.NetworkPolicyEgressRule{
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
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": egressNamespaceName(p)},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"app.kubernetes.io/component": ComponentHTTPProxy},
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(httpProxyPort))},
				},
			},
		}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: browserServiceName(p), Namespace: browserNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentBrowserService)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentBrowserService)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       browserServicePort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureBrowserDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.BrowserService
	image := componentImage(p, repoBrowser, spec.ComponentSpec)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: browserServiceName(p), Namespace: browserNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentBrowserService)
		dep.Spec.Replicas = ptrTo(int32(1))
		dep.Spec.RevisionHistoryLimit = ptrTo(int32(3))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentBrowserService)}
		podLabels := labelsFor(p, ComponentBrowserService)
		podLabels[browserEgressLabel] = "proxy"
		dep.Spec.Template.Labels = podLabels
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.EnableServiceLinks = ptrTo(false)
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptrTo(true),
			RunAsUser:      ptrTo(int64(1000)),
			RunAsGroup:     ptrTo(int64(1000)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: ptrTo(resource.MustParse("512Mi")),
			}}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "browser-service",
			Image:           image,
			ImagePullPolicy: pullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "http", ContainerPort: browserServicePort, Protocol: corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "NODE_ENV", Value: "production"},
				{Name: "PORT", Value: "8090"},
				{Name: "POOL_SIZE", Value: "4"},
				{Name: "BROWSER_PROXY", Value: httpProxyURL(p)},
				secretEnv("BROWSER_INTERNAL_TOKEN", browserTokenSecretName(p), "token"),
				{Name: "HOME", Value: "/tmp"},
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "tmp", MountPath: "/tmp"},
				{Name: "shm", MountPath: "/dev/shm"},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptrTo(false),
				ReadOnlyRootFilesystem:   ptrTo(true),
				RunAsNonRoot:             ptrTo(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/healthz", "http"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
				TimeoutSeconds:      3,
				FailureThreshold:    3,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        httpProbe("/healthz", "http"),
				InitialDelaySeconds: 10,
				PeriodSeconds:       20,
				TimeoutSeconds:      3,
				FailureThreshold:    3,
			},
			Resources: withMemoryDefaults(spec.Resources, "256Mi", "3Gi"),
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return deploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: browserServiceName(p), Namespace: browserNamespaceName(p),
	})
}

func (r *SkquadPlatformReconciler) removeBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if err := r.deleteOwned(ctx, p, browserMcpCustodySecretName, &corev1.Secret{}); err != nil {
		return err
	}
	if err := r.deleteOwned(ctx, p, browserTokenSecretName(p), &corev1.Secret{}); err != nil {
		return err
	}
	return r.deleteQuarantineNamespace(ctx, browserNamespaceName(p))
}
