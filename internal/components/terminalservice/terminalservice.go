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

package terminalservice

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

const stepCAProvisioner = "terminal-service"

func (r reconciler) reconcileTerminalService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	ns := platform.TerminalNamespaceName(p)
	if err := components.EnsureQuarantineNamespace(ctx, r.Runtime, p, ns, platform.ComponentTerminalService); err != nil {
		return false, err
	}
	if err := components.EnsureInternalToken(ctx, r.Runtime, p, platform.TerminalTokenSecretName(p), platform.ComponentTerminalService, ns); err != nil {
		return false, err
	}
	if err := r.ensureStepCAPasswords(ctx, p); err != nil {
		return false, err
	}
	if recordingEnabled(p) {
		if err := components.EnsureSecretOnce(ctx, r.Runtime, p, platform.TerminalRecordingSecretName(p), ns, platform.ComponentTerminalService, false,
			func() (map[string]string, error) {
				return map[string]string{"access-key": "", "secret-key": ""}, nil
			}); err != nil {
			return false, err
		}
	}
	if err := r.ensureStepCAData(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureTerminalPolicies(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureStepCAService(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureTerminalService(ctx, p); err != nil {
		return false, err
	}
	if err := components.EnsureApiServerStatusRole(ctx, r.Runtime, p, ns, platform.TerminalServiceName(p)); err != nil {
		return false, err
	}
	caReady, err := r.ensureStepCADeployment(ctx, p)
	if err != nil {
		return false, err
	}
	terminalReady, err := r.ensureTerminalDeployment(ctx, p)
	if err != nil {
		return false, err
	}
	return caReady && terminalReady, nil
}

func (r reconciler) ensureStepCAPasswords(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	return components.EnsureSecretOnce(ctx, r.Runtime, p, platform.StepCAPasswordsName(p), platform.TerminalNamespaceName(p), platform.ComponentSSHCA, false,
		func() (map[string]string, error) {
			ca, err := components.RandomPassword()
			if err != nil {
				return nil, err
			}
			provisioner, err := components.RandomPassword()
			if err != nil {
				return nil, err
			}
			return map[string]string{
				"ca-password.txt":          ca,
				"provisioner-password.txt": provisioner,
			}, nil
		})
}

func (r reconciler) ensureStepCAData(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: platform.StepCADataName(p), Namespace: platform.TerminalNamespaceName(p)},
	}
	key := types.NamespacedName{Name: pvc.Name, Namespace: pvc.Namespace}
	if err := r.Get(ctx, key, pvc); err == nil {
		return nil
	}
	pvc.Labels = platform.LabelsFor(p, platform.ComponentSSHCA)
	pvc.Spec = corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources: corev1.VolumeResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
		},
	}
	if err := r.Create(ctx, pvc); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

func (r reconciler) ensureTerminalPolicies(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	ns := platform.TerminalNamespaceName(p)
	name := platform.TerminalServiceName(p)

	if !platform.NetworkPoliciesCreated(p) {
		return components.DeletePolicies(ctx, r.Runtime, ns,
			name+"-default-deny", name+"-ingress", name+"-egress", platform.StepCAName(p)+"-island")
	}

	deny := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-default-deny", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, deny, func() error {
		deny.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		deny.Spec.PodSelector = metav1.LabelSelector{}
		deny.Spec.PolicyTypes = []networkingv1.PolicyType{
			networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress,
		}
		return nil
	}); err != nil {
		return err
	}

	ingress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-ingress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ingress, func() error {
		ingress.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		ingress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentTerminalService)}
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
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.TerminalServicePort))},
			},
		}}
		return nil
	}); err != nil {
		return err
	}

	egressRules := []networkingv1.NetworkPolicyEgressRule{
		{
			To: []networkingv1.NetworkPolicyPeer{{
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentSSHCA},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.StepCAPort))},
			},
		},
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
	}
	if recordingEnabled(p) {
		recordingPort := p.Spec.Components.TerminalService.Recording.Port
		if recordingPort == 0 {
			recordingPort = 9000
		}
		egressRules = append(egressRules, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"kubernetes.io/metadata.name": recordingNamespace(p)},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(recordingPort))},
			},
		})
	}
	if networks := p.Spec.Components.TerminalService.SSHEgressNetworks; len(networks) > 0 {
		peers := make([]networkingv1.NetworkPolicyPeer, 0, len(networks))
		for _, cidr := range networks {
			peers = append(peers, networkingv1.NetworkPolicyPeer{
				IPBlock: &networkingv1.IPBlock{CIDR: cidr},
			})
		}
		egressRules = append(egressRules, networkingv1.NetworkPolicyEgressRule{
			To: peers,
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(22))},
			},
		})
	}
	egress := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-egress", Namespace: ns},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, egress, func() error {
		egress.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		egress.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentTerminalService)}
		egress.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}
		egress.Spec.Egress = egressRules
		return nil
	}); err != nil {
		return err
	}

	island := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: platform.StepCAName(p) + "-island", Namespace: ns},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, island, func() error {
		island.Labels = platform.LabelsFor(p, platform.ComponentSSHCA)
		island.Spec.PodSelector = metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentSSHCA)}
		island.Spec.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		island.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{
			From: []networkingv1.NetworkPolicyPeer{{
				PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{"app.kubernetes.io/component": platform.ComponentTerminalService},
				},
			}},
			Ports: []networkingv1.NetworkPolicyPort{
				{Protocol: ptr.To(corev1.ProtocolTCP), Port: ptr.To(intstr.FromInt32(platform.StepCAPort))},
			},
		}}
		return nil
	})
	return err
}

func recordingEnabled(p *platformv1alpha1.SkquadPlatform) bool {
	return p.Spec.Components.TerminalService.Recording.Endpoint != ""
}

func recordingNamespace(p *platformv1alpha1.SkquadPlatform) string {
	if ns := p.Spec.Components.TerminalService.Recording.Namespace; ns != "" {
		return ns
	}
	return "minio"
}

func (r reconciler) ensureStepCAService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.StepCAName(p), Namespace: platform.TerminalNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentSSHCA)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentSSHCA)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "https",
			Port:       platform.StepCAPort,
			TargetPort: intstr.FromString("https"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func (r reconciler) ensureTerminalService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: platform.TerminalServiceName(p), Namespace: platform.TerminalNamespaceName(p)},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentTerminalService)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       platform.TerminalServicePort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return nil
	})
	return err
}

func stepCAInitScript(p *platformv1alpha1.SkquadPlatform) string {
	dns := fmt.Sprintf("%s.%s.svc.cluster.local", platform.StepCAName(p), platform.TerminalNamespaceName(p))
	return fmt.Sprintf(`set -eu
if [ ! -f /home/step/secrets/password ]; then
  mkdir -p /home/step/secrets
  cp /secrets/ca-password.txt /home/step/secrets/password
  chmod 600 /home/step/secrets/password
fi
if [ -f /home/step/config/ca.json ]; then
  echo "CA already initialized, skipping"
  exit 0
fi
step ca init \
  --name "skquad-terminal-ssh-ca" \
  --ssh \
  --deployment-type standalone \
  --provisioner "%s" \
  --dns "%s" \
  --address 0.0.0.0:%d \
  --password-file /secrets/ca-password.txt \
  --provisioner-password-file /secrets/provisioner-password.txt \
  --with-ca-url "https://%s:%d"
chown -R 1000:1000 /home/step
echo "CA initialized"
`, stepCAProvisioner, dns, platform.StepCAPort, dns, platform.StepCAPort)
}

func (r reconciler) ensureStepCADeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.StepCAName(p), Namespace: platform.TerminalNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentSSHCA)
		dep.Spec.Replicas = ptr.To(int32(1))
		dep.Spec.RevisionHistoryLimit = ptr.To(int32(3))
		dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentSSHCA)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentSSHCA)
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(1000)),
			RunAsGroup:     ptr.To(int64(1000)),
			FSGroup:        ptr.To(int64(1000)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "step-data", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: platform.StepCADataName(p)},
			}},
			{Name: "secrets", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName:  platform.StepCAPasswordsName(p),
				DefaultMode: ptr.To(int32(0400)),
			}}},
		}
		dep.Spec.Template.Spec.InitContainers = []corev1.Container{{
			Name:            "ca-init",
			Image:           platform.StepCAImage,
			ImagePullPolicy: platform.PullPolicy(platform.StepCAImage),
			Command:         []string{"/bin/sh", "-c"},
			Args:            []string{stepCAInitScript(p)},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "step-data", MountPath: "/home/step"},
				{Name: "secrets", MountPath: "/secrets", ReadOnly: true},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "step-ca",
			Image:           platform.StepCAImage,
			ImagePullPolicy: platform.PullPolicy(platform.StepCAImage),
			Ports: []corev1.ContainerPort{{
				Name: "https", ContainerPort: platform.StepCAPort, Protocol: corev1.ProtocolTCP,
			}},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(platform.StepCAPort)},
				},
				InitialDelaySeconds: 3,
				PeriodSeconds:       5,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(platform.StepCAPort)},
				},
				InitialDelaySeconds: 10,
				PeriodSeconds:       15,
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "step-data", MountPath: "/home/step"},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				Capabilities: &corev1.Capabilities{
					Drop: []corev1.Capability{"ALL"},
					Add:  []corev1.Capability{"NET_BIND_SERVICE"},
				},
			},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("50m"),
					corev1.ResourceMemory: resource.MustParse("64Mi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("192Mi"),
				},
			},
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return components.DeploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: platform.StepCAName(p), Namespace: platform.TerminalNamespaceName(p),
	})
}

func (r reconciler) ensureTerminalDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.TerminalService
	image := platform.ComponentImage(p, platform.RepoTerminal, spec.ComponentSpec)

	env := []corev1.EnvVar{
		{Name: "SKQUAD_TERMINAL_PORT", Value: "8091"},
		components.SecretEnv("SKQUAD_TERMINAL_INTERNAL_TOKEN", platform.TerminalTokenSecretName(p), "token"),
		{Name: "SKQUAD_STEP_CA_URL", Value: platform.StepCAURL(p)},
		{Name: "SKQUAD_STEP_CA_PROVISIONER", Value: stepCAProvisioner},
		{Name: "SKQUAD_STEP_CA_PROVISIONER_PASSWORD_FILE", Value: "/secrets/step/provisioner-password.txt"},
	}
	if recordingEnabled(p) {
		bucket := spec.Recording.Bucket
		if bucket == "" {
			bucket = "skquad-terminal-recordings"
		}
		env = append(env,
			corev1.EnvVar{Name: "SKQUAD_RECORDING_S3_ENDPOINT", Value: spec.Recording.Endpoint},
			corev1.EnvVar{Name: "SKQUAD_RECORDING_S3_BUCKET", Value: bucket},
			components.SecretEnv("SKQUAD_RECORDING_S3_ACCESS_KEY", platform.TerminalRecordingSecretName(p), "access-key"),
			components.SecretEnv("SKQUAD_RECORDING_S3_SECRET_KEY", platform.TerminalRecordingSecretName(p), "secret-key"),
			corev1.EnvVar{Name: "SKQUAD_RECORDING_S3_FORCE_PATH_STYLE", Value: "true"},
		)
	}
	env = append(env,
		corev1.EnvVar{Name: "SKQUAD_TERMINAL_MAX_SESSIONS", Value: "8"},
		corev1.EnvVar{Name: "SKQUAD_TERMINAL_SESSION_IDLE_TIMEOUT_SECONDS", Value: "1800"},
	)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.TerminalServiceName(p), Namespace: platform.TerminalNamespaceName(p)},
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		dep.Spec.Replicas = ptr.To(int32(1))
		dep.Spec.RevisionHistoryLimit = ptr.To(int32(3))
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentTerminalService)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentTerminalService)
		dep.Spec.Template.Spec.EnableServiceLinks = ptr.To(false)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
		dep.Spec.Template.Spec.SecurityContext = &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(10001)),
			RunAsGroup:     ptr.To(int64(10001)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		}
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "step-provisioner-secret", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName:  platform.StepCAPasswordsName(p),
				DefaultMode: ptr.To(int32(0400)),
			}}},
			{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "terminal-service",
			Image:           image,
			ImagePullPolicy: platform.PullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name: "http", ContainerPort: platform.TerminalServicePort, Protocol: corev1.ProtocolTCP,
			}},
			Env: env,
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/readyz", "http"),
				InitialDelaySeconds: 3,
				PeriodSeconds:       5,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        components.HTTPProbe("/healthz", "http"),
				InitialDelaySeconds: 10,
				PeriodSeconds:       15,
			},
			VolumeMounts: []corev1.VolumeMount{
				{Name: "step-provisioner-secret", MountPath: "/secrets/step", ReadOnly: true},
				{Name: "tmp", MountPath: "/tmp"},
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: ptr.To(false),
				ReadOnlyRootFilesystem:   ptr.To(true),
				RunAsNonRoot:             ptr.To(true),
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			Resources: platform.WithMemoryDefaults(spec.Resources, "128Mi", "512Mi"),
		}}
		return nil
	}); err != nil {
		return false, err
	}
	return components.DeploymentReadyByKey(ctx, r.Client, types.NamespacedName{
		Name: platform.TerminalServiceName(p), Namespace: platform.TerminalNamespaceName(p),
	})
}

func (r reconciler) removeTerminalService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if err := components.DeleteOwned(ctx, r.Runtime, p, platform.TerminalTokenSecretName(p), &corev1.Secret{}); err != nil {
		return err
	}
	return components.DeleteQuarantineNamespace(ctx, r.Runtime, platform.TerminalNamespaceName(p))
}
