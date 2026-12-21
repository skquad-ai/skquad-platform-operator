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

package postgres

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const (
	defaultPostgresImage = "pgvector/pgvector:pg16"
)

func (r reconciler) reconcileBundledPostgres(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	if err := r.ensurePostgresSecret(ctx, p); err != nil {
		return false, err
	}
	if err := r.ensurePostgresService(ctx, p); err != nil {
		return false, err
	}
	return r.ensurePostgresStatefulSet(ctx, p)
}

var ErrOrphanedPostgresVolume = errors.New("postgres volume exists but its credentials secret is gone")

func (r reconciler) ensurePostgresSecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	key := types.NamespacedName{Name: platform.PostgresSecretName(p), Namespace: p.Namespace}
	var existing corev1.Secret
	err := r.Get(ctx, key, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}

	orphaned, err := r.postgresVolumeExists(ctx, p)
	if err != nil {
		return err
	}
	if orphaned {
		return ErrOrphanedPostgresVolume
	}

	password, err := components.RandomPassword()
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    platform.LabelsFor(p, platform.ComponentPostgres),
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			"database": platform.PostgresDatabase,
			"username": platform.PostgresUser,
			"password": password,
			platform.DatabaseURLKey: fmt.Sprintf("postgres://%s:%s@%s.%s.svc.cluster.local:%d/%s?sslmode=disable",
				platform.PostgresUser, password, platform.PostgresName(p), p.Namespace, platform.PostgresPort, platform.PostgresDatabase),
		},
	}
	return r.Create(ctx, secret)
}

func (r reconciler) postgresVolumeExists(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	key := types.NamespacedName{
		Name:      fmt.Sprintf("data-%s-0", platform.PostgresName(p)),
		Namespace: p.Namespace,
	}
	var pvc corev1.PersistentVolumeClaim
	err := r.Get(ctx, key, &pvc)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r reconciler) ensurePostgresService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.PostgresName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = platform.LabelsFor(p, platform.ComponentPostgres)
		svc.Spec.Selector = platform.SelectorFor(p, platform.ComponentPostgres)
		svc.Spec.ClusterIP = corev1.ClusterIPNone
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "postgres",
			Port:       platform.PostgresPort,
			TargetPort: intstr.FromInt32(platform.PostgresPort),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r reconciler) ensurePostgresStatefulSet(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	bundled := p.Spec.Database.Bundled
	if bundled == nil {
		bundled = &platformv1alpha1.BundledDatabaseSpec{}
	}

	storage := bundled.StorageSize
	if storage.IsZero() {
		storage = resource.MustParse("10Gi")
	}
	image := defaultPostgresImage
	if bundled.ImageDigest != "" {
		image = "pgvector/pgvector@" + bundled.ImageDigest
	}

	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.PostgresName(p),
			Namespace: p.Namespace,
		},
	}
	secretName := platform.PostgresSecretName(p)
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sts, func() error {
		sts.Labels = platform.LabelsFor(p, platform.ComponentPostgres)
		if sts.CreationTimestamp.IsZero() {
			sts.Spec.Selector = &metav1.LabelSelector{MatchLabels: platform.SelectorFor(p, platform.ComponentPostgres)}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{
				ObjectMeta: metav1.ObjectMeta{Name: "data"},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					StorageClassName: bundled.StorageClassName,
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: storage},
					},
				},
			}}
		}
		sts.Spec.ServiceName = platform.PostgresName(p)
		sts.Spec.Replicas = ptr.To(int32(1))
		sts.Spec.Template.Labels = platform.LabelsFor(p, platform.ComponentPostgres)
		sts.Spec.Template.Spec.AutomountServiceAccountToken = ptr.To(false)
		sts.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "postgres",
			Image:           image,
			ImagePullPolicy: platform.PullPolicy(image),
			Ports: []corev1.ContainerPort{{
				Name:          "postgres",
				ContainerPort: platform.PostgresPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				components.SecretEnv("POSTGRES_DB", secretName, "database"),
				components.SecretEnv("POSTGRES_USER", secretName, "username"),
				components.SecretEnv("POSTGRES_PASSWORD", secretName, "password"),
				{Name: "PGDATA", Value: "/var/lib/postgresql/data/pgdata"},
			},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "data",
				MountPath: "/var/lib/postgresql/data",
			}},
			Resources: platform.WithMemoryDefaults(bundled.Resources, "256Mi", "1Gi"),
			ReadinessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					Exec: &corev1.ExecAction{
						Command: []string{"pg_isready", "-U", platform.PostgresUser, "-d", platform.PostgresDatabase},
					},
				},
				InitialDelaySeconds: 5,
				PeriodSeconds:       5,
			},
		}}
		return controllerutil.SetControllerReference(p, sts, r.Scheme)
	})
	if err != nil {
		return false, err
	}

	return components.StatefulSetReadyByKey(ctx, r.Client, client.ObjectKeyFromObject(sts))
}

func (r reconciler) externalDatabaseReady(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	name, key := platform.DatabaseSecretRef(p)
	var secret corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: p.Namespace}, &secret)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, ok := secret.Data[key]
	return ok, nil
}

var _ = ctrl.Result{}
