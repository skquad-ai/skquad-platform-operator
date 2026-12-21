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

package llmgateway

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
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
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

const KeyIssuedAnnotation = "platform.skquad.ai/llm-gateway-key-issued"

func (r reconciler) reconcileLlmGateway(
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

func (r reconciler) ensureLlmGatewaySecret(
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

	generated, err := components.RandomPassword()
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
		StringData: map[string]string{platform.LlmGatewayMasterKeyID: "sk-" + generated},
	}
	if err := r.Create(ctx, secret); err != nil {
		return err
	}
	return r.markGatewayKeyIssued(ctx, p)
}

func (r reconciler) gatewayKeyWasIssued(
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
	return secret.Annotations[KeyIssuedAnnotation] == "true", nil
}

func (r reconciler) markGatewayKeyIssued(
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
	if secret.Annotations[KeyIssuedAnnotation] == "true" {
		return nil
	}
	patched := secret.DeepCopy()
	if patched.Annotations == nil {
		patched.Annotations = map[string]string{}
	}
	patched.Annotations[KeyIssuedAnnotation] = "true"
	return r.Patch(ctx, patched, client.MergeFrom(&secret))
}

func (r reconciler) ensureLlmGatewayConfig(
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

func (r reconciler) ensureLlmGatewayService(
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
			Port:       platform.LlmGatewayPort,
			TargetPort: intstr.FromString("http"),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r reconciler) ensureLlmGatewayDeployment(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	spec := p.Spec.Components.LlmGateway
	masterKeyName, masterKeyKey := platform.MasterKeySecretRef(p)
	dbName, dbKey := platform.LlmGatewayDatabaseRef(p)

	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.LlmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		dep.Spec.Replicas = components.ReplicasOrOne(spec.Replicas)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentLlmGateway)}
		dep.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentLlmGateway)
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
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
				"--port", fmt.Sprint(platform.LlmGatewayPort),
			},
			Ports: []corev1.ContainerPort{{
				Name:          "http",
				ContainerPort: platform.LlmGatewayPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				components.SecretEnv("LITELLM_MASTER_KEY", masterKeyName, masterKeyKey),
				components.SecretEnv("SKQUAD_GATEWAY_CALLBACK_TOKEN", masterKeyName, masterKeyKey),
				components.SecretEnv("DATABASE_URL", dbName, dbKey),
				{Name: "LITELLM_MIGRATION_DIR", Value: llmGatewayMigrationDir},
				{Name: platform.EnvControlPlaneURL, Value: platform.ApiServerURL(p)},
			},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "config",
				MountPath: "/etc/skquad/llm-gateway",
				ReadOnly:  true,
			}},
			Resources: platform.WithMemoryDefaults(spec.Resources, "512Mi", "2Gi"),
			StartupProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/health/liveliness", "http"),
				FailureThreshold: 60,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/health/liveliness", "http"),
				FailureThreshold: 3,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     components.HTTPProbe("/health/readiness", "http"),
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

	return components.DeploymentReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(dep))
}

func (r reconciler) ensureLitellmURL(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	key := types.NamespacedName{Name: platform.PostgresSecretName(p), Namespace: p.Namespace}
	var secret corev1.Secret
	if err := r.Get(ctx, key, &secret); err != nil {
		return err
	}
	if _, ok := secret.Data[platform.LitellmURLKey]; ok {
		return nil
	}
	password, ok := secret.Data["password"]
	if !ok {
		return fmt.Errorf("secret %s has no password key", key.Name)
	}
	patched := secret.DeepCopy()
	if patched.StringData == nil {
		patched.StringData = map[string]string{}
	}
	patched.StringData[platform.LitellmURLKey] = platform.LitellmURL(p, string(password))
	return r.Patch(ctx, patched, client.MergeFrom(&secret))
}
