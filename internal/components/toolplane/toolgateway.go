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
	"path"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

const (

	// #nosec G101 -- a mount path, not a credential. The token is written
	cpTokenPath = "/var/run/secrets/skquad/cp/token"

	toolGatewayTokenKey = "token"
)

func (r reconciler) reconcileToolPlane(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (gatewayReady, canaryReady bool, err error) {
	if err := r.ensureToolGatewayServiceAccount(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewaySecret(ctx, p); err != nil {
		return false, false, err
	}
	if platform.BrowserServiceEnabled(p) {
		if err := components.EnsureInternalToken(ctx, r.Runtime, p, platform.BrowserTokenSecretName(p), platform.ComponentBrowserService, ""); err != nil {
			return false, false, err
		}
	}
	if platform.TerminalServiceEnabled(p) {
		if err := components.EnsureInternalToken(ctx, r.Runtime, p, platform.TerminalTokenSecretName(p), platform.ComponentTerminalService, ""); err != nil {
			return false, false, err
		}
	}
	if err := r.ensureToolGatewayService(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewayPolicies(ctx, p); err != nil {
		return false, false, err
	}

	if platform.NetworkIsolated(p) {
		canaryReady, err = r.reconcileFenceCanary(ctx, p)
	} else {
		err = r.removeFenceCanary(ctx, p)
	}
	if err != nil {
		return false, false, err
	}

	gatewayReady, err = r.ensureToolGatewayDeployment(ctx, p)
	return gatewayReady, canaryReady, err
}

func (r reconciler) removeToolPlane(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	gw := platform.ToolGatewayName(p)
	if err := components.DeleteOwned(ctx, r.Runtime, p, gw,
		&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}); err != nil {
		return err
	}
	if err := components.DeletePolicies(ctx, r.Runtime, p.Namespace, gw+"-ingress", gw+"-egress"); err != nil {
		return err
	}
	return r.removeFenceCanary(ctx, p)
}

func (r reconciler) removeFenceCanary(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	canary := platform.FenceCanaryName(p)
	if err := components.DeleteOwned(ctx, r.Runtime, p, canary,
		&appsv1.Deployment{}, &corev1.Service{}, &policyv1.PodDisruptionBudget{}); err != nil {
		return err
	}
	return components.DeletePolicies(ctx, r.Runtime, p.Namespace, canary+"-ingress")
}

func boundaryEnv(p *platformv1alpha1.SkquadPlatform) []corev1.EnvVar {
	if !platform.NetworkIsolated(p) {
		return []corev1.EnvVar{{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_VERIFIER", Value: "static"}}
	}
	return []corev1.EnvVar{
		{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_VERIFIER", Value: "probe"},
		{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_CANARY", Value: fenceCanaryProbeTargets(p)},
		{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_INTERVAL", Value: "10s"},
		{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_TIMEOUT", Value: "2s"},
		{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_REQUIRED", Value: "3"},
	}
}

func (r reconciler) ensureToolGatewayServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return components.EnsureServiceAccount(ctx, r.Runtime, p, platform.ToolGatewayName(p), platform.ComponentToolGateway)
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

func (r reconciler) ensureToolGatewaySecret(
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

	token, err := components.RandomPassword()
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

func (r reconciler) ensureToolGatewayService(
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
			Port:       platform.ToolGatewayPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r reconciler) ensureToolGatewayPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if !platform.NetworkPoliciesCreated(p) {
		gw := platform.ToolGatewayName(p)
		return components.DeletePolicies(ctx, r.Runtime, p.Namespace, gw+"-ingress", gw+"-egress")
	}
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
					{Protocol: ptr.To(corev1.ProtocolUDP), Port: ptr.To(intstr.FromInt32(53))},
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(53))},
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
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.ApiServerInternalPort))},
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
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.BrowserServicePort))},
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
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.TerminalServicePort))},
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
					{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.K8sMcpPort))},
				},
			})
		}
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				IPBlock: &networkingv1.IPBlock{
					CIDR:   "0.0.0.0/0",
					Except: platform.ClusterCIDRs(p),
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(80))},
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(443))},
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
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromString("http"))},
			},
		}}
		return controllerutil.SetControllerReference(p, ingress, r.Scheme)
	})
	return err
}

func (r reconciler) ensureToolGatewayDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.ToolGateway
	tokenName, tokenKey := toolGatewayTokenRef(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.ToolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		dep.Spec.Replicas = components.ReplicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentToolGateway)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentToolGateway)
		dep.Spec.Template.Spec.ServiceAccountName = platform.ToolGatewayName(p)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(65532)),
			RunAsGroup:     ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name: "cp-token",
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: []corev1.VolumeProjection{{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
							Audience:          platform.InternalAudience(p),
							ExpirationSeconds: ptr.To(int64(600)),
							Path:              path.Base(cpTokenPath),
						},
					}},
				},
			},
		}}
		env := []corev1.EnvVar{
			{Name: "SKQUAD_TOOL_GATEWAY_ADDR", Value: fmt.Sprintf(":%d", platform.ToolGatewayPort)},
			{Name: "SKQUAD_TOOL_GATEWAY_ENABLED", Value: "true"},
			{Name: "SKQUAD_CP_INTERNAL_URL", Value: platform.ApiServerInternalURL(p)},
			{Name: "SKQUAD_CP_TOKEN_FILE", Value: cpTokenPath},
			{Name: "SKQUAD_TOOL_GATEWAY_AUDIT_SINK", Value: "stdout"},
			components.OptionalSecretEnv("SKQUAD_GATEWAY_INTERNAL_TOKEN", tokenName, tokenKey),
		}
		env = append(env, boundaryEnv(p)...)
		if platform.BrowserServiceEnabled(p) {
			env = append(env,
				components.OptionalSecretEnv("SKQUAD_BROWSER_INTERNAL_TOKEN", platform.BrowserTokenSecretName(p), "token"))
		}
		if platform.TerminalServiceEnabled(p) {
			env = append(env,
				corev1.EnvVar{Name: "SKQUAD_TERMINAL_SERVICE_URL", Value: platform.TerminalServiceURL(p)},
				components.OptionalSecretEnv("SKQUAD_TERMINAL_INTERNAL_TOKEN", platform.TerminalTokenSecretName(p), "token"))
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "tool-gateway",
			Image:           platform.ComponentImage(p, platform.RepoToolGateway, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoToolGateway, spec.ComponentSpec)),
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: platform.ToolGatewayPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: env,
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "cp-token",
				MountPath: path.Dir(cpTokenPath),
				ReadOnly:  true,
			}},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "64Mi", "256Mi"),
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/healthz", "http"),
				PeriodSeconds:    15,
				TimeoutSeconds:   3,
				FailureThreshold: 3,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/readyz", "http"),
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

	return components.DeploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}
