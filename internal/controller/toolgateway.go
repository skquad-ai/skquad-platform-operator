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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	toolGatewayPort = 8080

	// cpTokenPath is where the kubelet writes the projected token the
	// gateway presents to the control plane's internal listener. The
	// kubelet rotates it in place and the gateway re-reads it per call, so
	// rotation needs no restart.
	// #nosec G101 -- a mount path, not a credential. The token is written
	// there by the kubelet at runtime and is never in this repository.
	cpTokenPath = "/var/run/secrets/skquad/cp/token"

	// toolGatewayTokenKey is the shared token the control plane presents to
	// the gateway's MCP enumerate endpoint. It travels one way only: the
	// gateway never sends it to the control plane, which authenticates
	// callers by projected ServiceAccount token instead.
	toolGatewayTokenKey = "token"
)

// reconcileToolPlane brings up the tool gateway and the canary that proves
// its egress fence. It must not run before the control plane is ready: the
// gateway's readiness is a fail-closed launch gate that needs the control
// plane's policy path reachable, so starting it earlier only produces 503s.
func (r *SkquadPlatformReconciler) reconcileToolPlane(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (gatewayReady, canaryReady bool, err error) {
	if err := r.ensureToolGatewayServiceAccount(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewaySecret(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewayService(ctx, p); err != nil {
		return false, false, err
	}
	if err := r.ensureToolGatewayPolicies(ctx, p); err != nil {
		return false, false, err
	}

	// The canary comes first. The gateway's probe reads a canary that does
	// not resolve as inconclusive, so starting the gateway without one
	// means waiting out the probe interval before it can ever be Ready.
	canaryReady, err = r.reconcileFenceCanary(ctx, p)
	if err != nil {
		return false, false, err
	}

	gatewayReady, err = r.ensureToolGatewayDeployment(ctx, p)
	return gatewayReady, canaryReady, err
}

func (r *SkquadPlatformReconciler) ensureToolGatewayServiceAccount(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: toolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = labelsFor(p, ComponentToolGateway)
		return controllerutil.SetControllerReference(p, sa, r.Scheme)
	})
	return err
}

// toolGatewayTokenRef is where the shared internal token lives.
func toolGatewayTokenRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if ref := p.Spec.Components.ToolGateway.InternalTokenSecret; ref != nil {
		k := ref.Key
		if k == "" {
			k = toolGatewayTokenKey
		}
		return ref.Name, k
	}
	return toolGatewaySecretName(p), toolGatewayTokenKey
}

// ensureToolGatewaySecret generates the shared token once. Unlike the
// Postgres password and the LiteLLM master key, nothing stored anywhere
// was encrypted with it, so regenerating it would only cost a restart.
// It is still written once rather than every pass: rewriting it would make
// the two sides disagree until both had rolled.
func (r *SkquadPlatformReconciler) ensureToolGatewaySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if p.Spec.Components.ToolGateway.InternalTokenSecret != nil {
		return nil
	}

	key := types.NamespacedName{Name: toolGatewaySecretName(p), Namespace: p.Namespace}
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
			Labels:    labelsFor(p, ComponentToolGateway),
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
		ObjectMeta: metav1.ObjectMeta{Name: toolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentToolGateway)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentToolGateway)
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

// ensureToolGatewayPolicies writes the egress fence and the ingress rule.
//
// The fence is the whole point of this component. The gateway is the only
// thing on the platform with general internet access, which makes it the
// one place a tool call could be turned around and aimed back at the
// cluster. NetworkPolicy can only allow, so "the internet but nothing
// inside" has to be written as 0.0.0.0/0 with the cluster's own ranges
// carved out, plus named exceptions for the few things it must reach.
func (r *SkquadPlatformReconciler) ensureToolGatewayPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: toolGatewayName(p) + "-egress", Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = labelsFor(p, ComponentToolGateway)
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentToolGateway)}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		egress.Spec.Egress = []networkingv1.NetworkPolicyEgressRule{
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
				// The control plane's internal listener only. The gateway
				// has no business on the public port: nothing it calls is
				// served there.
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"kubernetes.io/metadata.name": p.Namespace},
					},
					PodSelector: &metav1.LabelSelector{
						MatchLabels: selectorFor(p, ComponentApiServer),
					},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: ptrTo(corev1.ProtocolTCP), Port: ptrTo(intstr.FromInt32(apiServerInternalPort))},
				},
			},
			{
				// One except list, not one per CIDR: separate ipBlock peers
				// would each allow everything the others excluded.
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
			},
		}
		return controllerutil.SetControllerReference(p, egress, r.Scheme)
	})
	if err != nil {
		return err
	}

	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: toolGatewayName(p) + "-ingress", Namespace: p.Namespace},
	}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = labelsFor(p, ComponentToolGateway)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentToolGateway)}
		ingress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		// Any in-cluster source may reach the port; the gateway checks
		// agent credentials itself. Selecting agent pods here is not
		// possible, because squad namespaces are created as squads are.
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
		ObjectMeta: metav1.ObjectMeta{Name: toolGatewayName(p), Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentToolGateway)
		dep.Spec.Replicas = replicasOr(spec.Replicas, 1)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentToolGateway)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentToolGateway)
		dep.Spec.Template.Spec.ServiceAccountName = toolGatewayName(p)
		// The gateway never calls the Kubernetes API. The only token in
		// the pod is the projected one below, which the kube-apiserver
		// will not accept.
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
							Audience:          internalAudience(p),
							ExpirationSeconds: ptrTo(int64(600)),
							Path:              path.Base(cpTokenPath),
						},
					}},
				},
			},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "tool-gateway",
			Image:           componentImage(p, repoToolGateway, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: toolGatewayPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				{Name: "SKQUAD_TOOL_GATEWAY_ADDR", Value: fmt.Sprintf(":%d", toolGatewayPort)},
				{Name: "SKQUAD_TOOL_GATEWAY_ENABLED", Value: "true"},
				{Name: "SKQUAD_CP_INTERNAL_URL", Value: apiServerInternalURL(p)},
				{Name: "SKQUAD_CP_TOKEN_FILE", Value: cpTokenPath},
				{Name: "SKQUAD_TOOL_GATEWAY_AUDIT_SINK", Value: "stdout"},
				// probe: dial the canary and require the dial to fail.
				{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_VERIFIER", Value: "probe"},
				{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_CANARY", Value: fenceCanaryProbeTargets(p)},
				{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_INTERVAL", Value: "10s"},
				{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_TIMEOUT", Value: "2s"},
				{Name: "SKQUAD_TOOL_GATEWAY_BOUNDARY_PROBE_REQUIRED", Value: "3"},
				// Optional so a missing Secret degrades the one endpoint
				// that needs it instead of crash-looping the gateway.
				optionalSecretEnv("SKQUAD_GATEWAY_INTERNAL_TOKEN", tokenName, tokenKey),
			},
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
			Resources: spec.Resources,
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/healthz"),
				PeriodSeconds:    15,
				TimeoutSeconds:   3,
				FailureThreshold: 3,
			},
			// /readyz stays 503 until the control plane's policy path is
			// proven reachable and the fence is confirmed. The pod takes no
			// traffic until then, so this Deployment reporting Ready is
			// what "the canary passed" means.
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/readyz"),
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
		apiServerInternalName(p), p.Namespace, apiServerInternalPort)
}

func toolGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d",
		toolGatewayName(p), p.Namespace, toolGatewayPort)
}
