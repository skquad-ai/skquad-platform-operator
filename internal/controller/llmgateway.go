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
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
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
	llmGatewayPort        = 4000
	llmGatewayMasterKeyID = "master-key"

	llmGatewayMigrationDir = "/tmp/litellm-migrations"
)

const llmGatewayConfig = `model_list: []
general_settings:
  master_key: os.environ/LITELLM_MASTER_KEY
  database_url: os.environ/DATABASE_URL
  store_model_in_db: true
litellm_settings:
  drop_params: true
  overwrite_user_with_key_hash: true
  callbacks: skquad_litellm_callbacks.proxy_handler_instance
  success_callback: []
`

var ErrOrphanedGatewayCredentials = errors.New("llm gateway master key secret is gone but its database remains")

const gatewayKeyIssuedAnnotation = "platform.skquad.ai/llm-gateway-key-issued"

func (r *SkquadPlatformReconciler) reconcileLlmGateway(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseBundled {
		if err := r.ensureLitellmURL(ctx, p); err != nil {
			return false, err
		}
	}
	if err := r.ensureLlmGatewaySecret(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureLlmGatewayConfig(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensureLlmGatewayService(ctx, p); err != nil {
		return false, err
	}
	return r.ensureLlmGatewayDeployment(ctx, p)
}

func masterKeySecretRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if ref := p.Spec.Components.LlmGateway.MasterKeySecret; ref != nil {
		k := ref.Key
		if k == "" {
			k = llmGatewayMasterKeyID
		}
		return ref.Name, k
	}
	return platform.LlmGatewaySecretName(p), llmGatewayMasterKeyID
}

func (r *SkquadPlatformReconciler) ensureLlmGatewaySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if p.Spec.Components.LlmGateway.MasterKeySecret != nil {
		return nil
	}

	key := types.NamespacedName{Name: platform.LlmGatewaySecretName(p), Namespace: p.Namespace}
	var existing corev1.Secret
	err := r.Get(ctx, key, &existing)
	if err == nil {
		return r.markGatewayKeyIssued(ctx, p)
	}
	if !apierrors.IsNotFound(err) {
		return err
	}

	issued, err := r.gatewayKeyWasIssued(ctx, p)
	if err != nil {
		return err
	}
	if issued {
		return ErrOrphanedGatewayCredentials
	}

	generated, err := randomPassword()
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    platform.LabelsFor(p, platform.ComponentLlmGateway),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{llmGatewayMasterKeyID: "sk-" + generated},
	}
	if err := r.Create(ctx, secret); err != nil {
		return err
	}
	return r.markGatewayKeyIssued(ctx, p)
}

func (r *SkquadPlatformReconciler) gatewayKeyWasIssued(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if p.Spec.Database.Mode != platformv1alpha1.DatabaseBundled {
		return false, nil
	}
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Name: platform.PostgresSecretName(p), Namespace: p.Namespace}, &secret)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return secret.Annotations[gatewayKeyIssuedAnnotation] == "true", nil
}

func (r *SkquadPlatformReconciler) markGatewayKeyIssued(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if p.Spec.Database.Mode != platformv1alpha1.DatabaseBundled {
		return nil
	}
	var secret corev1.Secret
	key := types.NamespacedName{Name: platform.PostgresSecretName(p), Namespace: p.Namespace}
	if err := r.Get(ctx, key, &secret); err != nil {
		return err
	}
	if secret.Annotations[gatewayKeyIssuedAnnotation] == "true" {
		return nil
	}
	patched := secret.DeepCopy()
	if patched.Annotations == nil {
		patched.Annotations = map[string]string{}
	}
	patched.Annotations[gatewayKeyIssuedAnnotation] = "true"
	return r.Patch(ctx, patched, client.MergeFrom(&secret))
}

func (r *SkquadPlatformReconciler) ensureLlmGatewayConfig(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.LlmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		cm.Data = map[string]string{"config.yaml": llmGatewayConfig}
		return controllerutil.SetControllerReference(p, cm, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureLlmGatewayService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.LlmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentLlmGateway)
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       llmGatewayPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensureLlmGatewayDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.LlmGateway
	masterKeyName, masterKeyKey := masterKeySecretRef(p)
	dbName, dbKey := llmGatewayDatabaseRef(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.LlmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		dep.Spec.Replicas = replicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentLlmGateway)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name: "config",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: platform.LlmGatewayName(p)},
				},
			},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "llm-gateway",
			Image:           platform.ComponentImage(p, platform.RepoLlmGateway, spec.ComponentSpec),
			ImagePullPolicy: platform.PullPolicy(platform.ComponentImage(p, platform.RepoLlmGateway, spec.ComponentSpec)),
			Args: []string{
				"--config", "/etc/skquad/llm-gateway/config.yaml",
				"--port", fmt.Sprint(llmGatewayPort),
			},
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: llmGatewayPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				secretEnv("LITELLM_MASTER_KEY", masterKeyName, masterKeyKey),
				secretEnv("SKQUAD_GATEWAY_CALLBACK_TOKEN", masterKeyName, masterKeyKey),
				secretEnv("DATABASE_URL", dbName, dbKey),
				{Name: "LITELLM_MIGRATION_DIR", Value: llmGatewayMigrationDir},
				{Name: platform.EnvControlPlaneURL, Value: apiServerURL(p)},
			},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "config",
				MountPath: "/etc/skquad/llm-gateway",
				ReadOnly:  true,
			}},
			Resources: platform.WithMemoryDefaults(spec.Resources, "512Mi", "2Gi"),
			StartupProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/liveliness", "http"),
				FailureThreshold: 60,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/liveliness", "http"),
				FailureThreshold: 3,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/readiness", "http"),
				FailureThreshold: 3,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
		}}
		return controllerutil.SetControllerReference(p, dep, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return deploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func llmGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", platform.LlmGatewayName(p), p.Namespace, llmGatewayPort)
}
