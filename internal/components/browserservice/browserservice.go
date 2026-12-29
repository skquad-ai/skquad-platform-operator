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

package browserservice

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
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const EgressLabel = "skquad.io/browser-egress"

func (r reconciler) reconcileBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	ns := platform.BrowserNamespaceName(p)
	if err := components.EnsureQuarantineNamespace(ctx, r.Runtime, p, ns, platform.ComponentBrowserService); err != nil {
		return false, err
	}
	if err := components.EnsureInternalToken(ctx, r.Runtime, p, platform.BrowserTokenSecretName(p), platform.ComponentBrowserService, ns); err != nil {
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
	if err := components.EnsureApiServerStatusRole(ctx, r.Runtime, p, ns, platform.BrowserServiceName(p)); err != nil {
		return false, err
	}
	if err := r.ensureOperatorBrowserRole(ctx, p); err != nil {
		return false, err
	}
	return r.ensureBrowserDeployment(ctx, p)
}

func (r reconciler) ensureOperatorBrowserRole(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := platform.BrowserNamespaceName(p)
	name := platform.SkquadOperatorName(p) + "-browser"

	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		role.Rules = components.BrowserWorkloadRules()
		return nil
	}); err != nil {
		return err
	}

	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, binding, func() error {
		binding.Labels = platform.LabelsFor(p, platform.ComponentOperator)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.SkquadOperatorName(p),
			Namespace: p.Namespace,
		}}
		return nil
	})
	return err
}

func (r reconciler) ensureBrowserCustodySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return components.EnsureSecretOnce(ctx, r.Runtime, p, platform.BrowserMcpCustodySecretName, p.Namespace, platform.ComponentToolGateway, true,
		func() (map[string]string, error) {
			var home corev1.Secret
			key := types.NamespacedName{Name: platform.BrowserTokenSecretName(p), Namespace: p.Namespace}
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

func (r reconciler) ensureBrowserPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := platform.BrowserNamespaceName(p)

	if !platform.NetworkPoliciesCreated(p) {
		return components.DeletePolicies(ctx, r.Runtime, ns,
			platform.BrowserServiceName(p)+"-default-deny",
			platform.BrowserServiceName(p)+"-ingress",
			platform.BrowserServiceName(p)+"-egress-via-proxy")
	}

	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.BrowserServiceName(p) + "-default-deny", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, deny, func() error {
		deny.Labels = platform.LabelsFor(p, platform.ComponentBrowserService)
		deny.Spec.PodSelector = metav1.LabelSelector{}
		deny.Spec.PolicyTypes = []networkingv1.PolicyType{
			networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress,
		}
		return nil
	}); err != nil {
		return err
	}

	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.BrowserServiceName(p) + "-ingress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = platform.LabelsFor(p, platform.ComponentBrowserService)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentBrowserService)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		ingress.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			From: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"kubernetes.io/metadata.name": p.Namespace},
				},
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentToolGateway},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.BrowserServicePort))},
			},
		}}
		return nil
	}); err != nil {
		return err
	}

	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.BrowserServiceName(p) + "-egress-via-proxy", Namespace: ns},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = platform.LabelsFor(p, platform.ComponentBrowserService)
		selector := map[string]string{}
		for k, v := range platform.SelectorFor(p, platform.ComponentBrowserService) {
			selector[k] = v
		}
		selector[EgressLabel] = "proxy"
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
					{Protocol: ptr.To(corev1.ProtocolUDP), Port: ptr.To(intstr.FromInt32(53))},
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(53))},
				},
			},
			{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": platform.EgressNamespaceName(p)},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentHTTPProxy},
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.HTTPProxyPort))},
				},
			},
		}
		return nil
	})
	return err
}

func (r reconciler) ensureBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.BrowserServiceName(p), Namespace: platform.BrowserNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentBrowserService)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentBrowserService)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       platform.BrowserServicePort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func (r reconciler) ensureBrowserDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.BrowserService
	image := platform.ComponentImage(p, platform.RepoBrowser, spec.ComponentSpec)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.BrowserServiceName(p), Namespace: platform.BrowserNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentBrowserService)
		dep.Spec.Replicas = ptr.To(int32(1))
		dep.Spec.RevisionHistoryLimit = ptr.To(int32(3))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentBrowserService)}
		podLabels := platform.LabelsFor(p, platform.ComponentBrowserService)
		podLabels[EgressLabel] = "proxy"
		dep.Spec.Template.Labels = podLabels
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
		dep.Spec.Template.Spec.EnableServiceLinks = ptr.To(false)
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(1000)),
			RunAsGroup:     ptr.To(int64(1000)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
				Medium:    corev1.StorageMediumMemory,
				SizeLimit: ptr.To(resource.MustParse("512Mi")),
			}}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "browser-service",
			Image:           image,
			ImagePullPolicy: platform.PullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "http", ContainerPort: platform.BrowserServicePort, Protocol: corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "NODE_ENV", Value: "production"},
				{Name: "PORT", Value: "8090"},
				{Name: "POOL_SIZE", Value: "4"},
				{Name: "BROWSER_PROXY", Value: platform.HTTPProxyURL(p)},
				components.SecretEnv("BROWSER_INTERNAL_TOKEN", platform.BrowserTokenSecretName(p), "token"),
				{Name: "HOME", Value: "/tmp"},
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "tmp", MountPath: "/tmp"},
				{Name: "shm", MountPath: "/dev/shm"},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				RunAsNonRoot:             ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "http"),
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
				TimeoutSeconds:      3,
				FailureThreshold:    3,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "http"),
				InitialDelaySeconds: 10,
				PeriodSeconds:       20,
				TimeoutSeconds:      3,
				FailureThreshold:    3,
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "256Mi", "3Gi"),
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return components.DeploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: platform.BrowserServiceName(p), Namespace: platform.BrowserNamespaceName(p),
	})
}

func (r reconciler) removeBrowserService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if err := components.DeleteOwned(ctx, r.Runtime, p, platform.BrowserMcpCustodySecretName, &corev1.Secret{}); err != nil {
		return err
	}
	if err := components.DeleteOwned(ctx, r.Runtime, p, platform.BrowserTokenSecretName(p), &corev1.Secret{}); err != nil {
		return err
	}
	return components.DeleteQuarantineNamespace(ctx, r.Runtime, platform.BrowserNamespaceName(p))
}
