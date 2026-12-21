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
	"path"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	toolGatewayPort = 8080

	// #nosec G101 -- a mount path, not a credential. The token is written
	cpTokenPath = "/var/run/secrets/skquad/cp/token"

	toolGatewayTokenKey = "token"
)

func (r *SkquadPlatformReconciler) reconcileToolPlane(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (gatewayReady, canaryReady bool, err error) {
	if err := r.ensureToolGatewayServiceAccount(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewaySecret(ctx, p); err != nil {
		return false, false, err
	}
	if platform.BrowserServiceEnabled(p) {
		if err := r.ensureInternalToken(ctx, p, platform.BrowserTokenSecretName(p), platform.ComponentBrowserService, ""); err != nil {
			return false, false, err
		}
	}
	if platform.TerminalServiceEnabled(p) {
		if err := r.ensureInternalToken(ctx, p, platform.TerminalTokenSecretName(p), platform.ComponentTerminalService, ""); err != nil {
			return false, false, err
		}
	}
	if err := r.ensureToolGatewayService(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewayPolicies(ctx, p); err != nil {
		return false, false, err
	}

	canaryReady, err = r.reconcileFenceCanary(ctx, p)
	if err != nil {
		return false, false, err
	}

	gatewayReady, err = r.ensureToolGatewayDeployment(ctx, p)
	return gatewayReady, canaryReady, err
}

func (r *SkquadPlatformReconciler) removeToolPlane(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	gw, canary := platform.ToolGatewayName(p), platform.FenceCanaryName(p)
	if err := r.deleteOwned(ctx, p, gw,
		&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}); err != nil {
		return err
	}
	if err := r.deleteOwned(ctx, p, canary,
		&appsv1.Deployment{}, &corev1.Service{}, &policyv1.PodDisruptionBudget{}); err != nil {
		return err
	}
	for _, name := range []string{gw + "-ingress", gw + "-egress", canary + "-ingress"} {
		if err := r.deleteOwned(ctx, p, name, &networkingv1.NetworkPolicy{}); err != nil {
			return err
		}
	}
	return nil
}

func (r *SkquadPlatformReconciler) ensureToolGatewayServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return r.ensureServiceAccount(ctx, p, platform.ToolGatewayName(p), platform.ComponentToolGateway)
}

func toolGatewayTokenRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if ref := p.Spec.Components.ToolGateway.InternalTokenSecret; ref != nil {
		k := ref.Key
		if k == "" {
			k = toolGatewayTokenKey
		}
		return ref.Name, k
	}
	return platform.ToolGatewaySecretName(p), toolGatewayTokenKey
}

func (r *SkquadPlatformReconciler) ensureToolGatewaySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if p.Spec.Components.ToolGateway.InternalTokenSecret != nil {
		return nil
	}

	key := types.NamespacedName{Name: platform.ToolGatewaySecretName(p), Namespace: p.Namespace}
	var existing corev1.Secret
	err := r.Get(ctx, key, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}

	token, err := randomPassword()
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    platform.LabelsFor(p, platform.ComponentToolGateway),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{toolGatewayTokenKey: token},
	}
	if err := controllerutil.SetControllerReference(p, secret, r.Scheme); err != nil {
		return err
	}
	return r.Create(ctx, secret)
}

func (r *SkquadPlatformReconciler) ensureToolGatewayService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ToolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentToolGateway)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       toolGatewayPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureToolGatewayPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ToolGatewayName(p) + "-egress", Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentToolGateway)}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		rules := []networkingv1.NetworkPolicyEgressRule{
			{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"},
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
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": p.Namespace},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: platform.SelectorFor(p, platform.ComponentApiServer),
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(apiServerInternalPort))},
				},
			},
		}
		if platform.BrowserServiceEnabled(p) {
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": platform.BrowserNamespaceName(p)},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentBrowserService},
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(browserServicePort))},
				},
			})
		}
		if platform.TerminalServiceEnabled(p) {
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": platform.TerminalNamespaceName(p)},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentTerminalService},
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(terminalServicePort))},
				},
			})
		}
		if platform.K8sMcpEnabled(p) {
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": p.Namespace},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: platform.SelectorFor(p, platform.ComponentK8sMcp),
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(k8sMcpPort))},
				},
			})
		}
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				IPBlock: &networkingv1.IPBlock{
					CIDR:   "0.0.0.0/0",
					Except: clusterCIDRs(p),
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(80))},
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(443))},
			},
		})
		egress.Spec.Egress = rules
		return controllerutil.SetControllerReference(p, egress, r.Scheme)
	})
	if err != nil {
		return err
	}

	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ToolGatewayName(p) + "-ingress", Namespace: p.Namespace},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentToolGateway)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		ingress.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromString("http"))},
			},
		}}
		return controllerutil.SetControllerReference(p, ingress, r.Scheme)
	})
	return err
}

func clusterCIDRs(p *platformv1alpha1.SkquadPlatform) []string {
	return p.Spec.Components.ToolGateway.ClusterCIDRs
}

func (r *SkquadPlatformReconciler) ensureToolGatewayDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.ToolGateway
	tokenName, tokenKey := toolGatewayTokenRef(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ToolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentToolGateway)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		dep.Spec.Template.Spec.ServiceAccountName = platform.ToolGatewayName(p)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptrTo(true),
			RunAsUser:      ptrTo(int64(65532)),
			RunAsGroup:     ptrTo(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name: "cp-token",
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
							Audience:          platform.InternalAudience(p),
							ExpirationSeconds: ptrTo(int64(600)),
							Path:              path.Base(cpTokenPath),
						},
					}},
				},
			},
		}}
		env := []corev1.EnvVar{
			{Name: "SKQUAD_TOOL_GATEWAY_ADDR", Value: fmt.Sprintf(":%d", toolGatewayPort)},
			{Name: "SKQUAD_TOOL_GATEWAY_ENABLED", Value: "true"},
			{Name: "SKQUAD_CP_INTERNAL_URL", Value: apiServerInternalURL(p)},
			{Name: "SKQUAD_CP_TOKEN_FILE", Value: cpTokenPath},
			{Name: "SKQUAD_TOOL_GATEWAY_AUDIT_SINK", Value: "stdout"},
			{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_VERIFIER", Value: "probe"},
			{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_CANARY", Value: fenceCanaryProbeTargets(p)},
			{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_INTERVAL", Value: "10s"},
			{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_TIMEOUT", Value: "2s"},
			{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_REQUIRED", Value: "3"},
			optionalSecretEnv("SKQUAD_GATEWAY_INTERNAL_TOKEN", tokenName, tokenKey),
		}
		if platform.BrowserServiceEnabled(p) {
			env = append(env,
				optionalSecretEnv("SKQUAD_BROWSER_INTERNAL_TOKEN", platform.BrowserTokenSecretName(p), "token"))
		}
		if platform.TerminalServiceEnabled(p) {
			env = append(env,
				corev1.EnvVar{Name: "SKQUAD_TERMINAL_SERVICE_URL", Value: terminalServiceURL(p)},
				optionalSecretEnv("SKQUAD_TERMINAL_INTERNAL_TOKEN", platform.TerminalTokenSecretName(p), "token"))
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "tool-gateway",
			Image:           platform.ComponentImage(p, platform.RepoToolGateway, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoToolGateway, spec.ComponentSpec)),
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: toolGatewayPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: env,
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "cp-token",
				MountPath: path.Dir(cpTokenPath),
				ReadOnly:  true,
			}},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptrTo(false),
				ReadOnlyRootFilesystem:   ptrTo(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/healthz", "http"),
				PeriodSeconds:    15,
				TimeoutSeconds:   3,
				FailureThreshold: 3,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/readyz", "http"),
				PeriodSeconds:    5,
				TimeoutSeconds:   3,
				FailureThreshold: 2,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func apiServerInternalURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		platform.ApiServerInternalName(p), p.Namespace, apiServerInternalPort)
}

func toolGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		platform.ToolGatewayName(p), p.Namespace, toolGatewayPort)
}
