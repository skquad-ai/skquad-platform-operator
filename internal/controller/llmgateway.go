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
)

const (
	llmGatewayPort        = 4000
	llmGatewayMasterKeyID = "master-key"

	// LiteLLM writes its Prisma migrations here, so it has to be a path the
	// container can write to with a read-only root filesystem.
	llmGatewayMigrationDir = "/tmp/litellm-migrations"
)

// llmGatewayConfig is the LiteLLM configuration. model_list is empty on
// purpose: models are added through the control plane at runtime and
// persisted in the database (store_model_in_db), not declared here. The
// operator would otherwise overwrite them on every reconcile.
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

// ErrOrphanedGatewayCredentials is returned when the database holds LiteLLM
// data but the Secret with the master key that encrypted it is gone.
var ErrOrphanedGatewayCredentials = errors.New("llm gateway master key secret is gone but its database remains")

// gatewayKeyIssuedAnnotation records, next to the database's own
// credentials, that a master key has been issued against this database.
//
// The database volume is not that record: a bundled Postgres creates its
// volume before the gateway phase has ever run, so a volume with no master
// key is the ordinary state of a fresh install, not an orphan. The
// annotation lives on the Postgres Secret because that Secret shares the
// volume's lifetime -- neither is owned by the platform, and only deleting
// the namespace clears them together.
const gatewayKeyIssuedAnnotation = "platform.skquad.ai/llm-gateway-key-issued"

// reconcileLlmGateway brings up LiteLLM and reports whether it is ready.
// It shares the platform's Postgres, under a schema of its own.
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

// masterKeySecretRef is where the LiteLLM master key lives: the Secret the
// user named, or the one this operator generates.
func masterKeySecretRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if ref := p.Spec.Components.LlmGateway.MasterKeySecret; ref != nil {
		k := ref.Key
		if k == "" {
			k = llmGatewayMasterKeyID
		}
		return ref.Name, k
	}
	return llmGatewaySecretName(p), llmGatewayMasterKeyID
}

// ensureLlmGatewaySecret generates the master key once and never rewrites
// it, for the same reason the Postgres password is written once: LiteLLM
// encrypts the provider credentials it stores in the database with this
// key. A new key would leave every stored credential undecryptable while
// looking, from the outside, like a healthy gateway.
//
// Like the Postgres credentials it carries no ownerReference, so that
// deleting and recreating a platform cannot pair a fresh key with the
// database the old key encrypted. Deleting the namespace clears both.
func (r *SkquadPlatformReconciler) ensureLlmGatewaySecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	if p.Spec.Components.LlmGateway.MasterKeySecret != nil {
		// Someone else's Secret. Its absence is their problem to fix, and
		// the Deployment will report it plainly enough.
		return nil
	}

	key := types.NamespacedName{Name: llmGatewaySecretName(p), Namespace: p.Namespace}
	var existing corev1.Secret
	err := r.Get(ctx, key, &existing)
	if err == nil {
		return r.markGatewayKeyIssued(ctx, p)
	}
	if !apierrors.IsNotFound(err) {
		return err
	}

	// A key was issued against this database before and is now gone. The
	// rows it encrypted are still there, so refuse rather than hand the
	// gateway a key that cannot read them.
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
			Labels:    labelsFor(p, ComponentLlmGateway),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: map[string]string{llmGatewayMasterKeyID: "sk-" + generated},
	}
	// No ownerReference, by design -- see this function's comment.
	if err := r.Create(ctx, secret); err != nil {
		return err
	}
	return r.markGatewayKeyIssued(ctx, p)
}

// gatewayKeyWasIssued reports whether a master key has ever been issued
// against the database this platform is using. Only a bundled database
// carries the record: an external one is someone else's Secret, and this
// operator does not annotate it.
func (r *SkquadPlatformReconciler) gatewayKeyWasIssued(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if p.Spec.Database.Mode != platformv1alpha1.DatabaseBundled {
		return false, nil
	}
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Name: postgresSecretName(p), Namespace: p.Namespace}, &secret)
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
	key := types.NamespacedName{Name: postgresSecretName(p), Namespace: p.Namespace}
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
			Name:      llmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Labels = labelsFor(p, ComponentLlmGateway)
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
			Name:      llmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentLlmGateway)
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = selectorFor(p, ComponentLlmGateway)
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
			Name:      llmGatewayName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		dep.Labels = labelsFor(p, ComponentLlmGateway)
		dep.Spec.Replicas = replicasOr(spec.Replicas, 1)
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentLlmGateway)}
		dep.Spec.Template.Labels = labelsFor(p, ComponentLlmGateway)
		// This pod never calls the Kubernetes API.
		dep.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		dep.Spec.Template.Spec.NodeSelector = spec.NodeSelector
		dep.Spec.Template.Spec.Tolerations = spec.Tolerations
		dep.Spec.Template.Spec.Volumes = []corev1.Volume{{
			Name: "config",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: llmGatewayName(p)},
				},
			},
		}}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "llm-gateway",
			Image:           componentImage(p, repoLlmGateway, spec.ComponentSpec),
			ImagePullPolicy: corev1.PullIfNotPresent,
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
				// The gateway authenticates its callbacks to the control
				// plane with the same key.
				secretEnv("SKQUAD_GATEWAY_CALLBACK_TOKEN", masterKeyName, masterKeyKey),
				secretEnv("DATABASE_URL", dbName, dbKey),
				{Name: "LITELLM_MIGRATION_DIR", Value: llmGatewayMigrationDir},
				{Name: "SKQUAD_CONTROL_PLANE_URL", Value: apiServerURL(p)},
			},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "config",
				MountPath: "/etc/skquad/llm-gateway",
				ReadOnly:  true,
			}},
			Resources: spec.Resources,
			// LiteLLM runs its database migrations during startup, which on
			// a cold database takes far longer than a liveness probe should
			// tolerate. The startup probe is what buys that time; without it
			// the pod is killed mid-migration and never converges.
			StartupProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/liveliness"),
				FailureThreshold: 60,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/liveliness"),
				FailureThreshold: 3,
				PeriodSeconds:    10,
				TimeoutSeconds:   2,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     httpProbe("/health/readiness"),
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

	var live appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKeyFromObject(dep), &live); err != nil {
		return false, err
	}
	return deploymentReady(&live), nil
}

func llmGatewayURL(p *platformv1alpha1.SkquadPlatform) string {
	return fmt.Sprintf("http://%s.%s.svc.cluster.local:%d", llmGatewayName(p), p.Namespace, llmGatewayPort)
}
