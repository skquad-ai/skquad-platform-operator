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
	"crypto/rand"
	"encoding/base64"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

const (
	postgresDatabase = "skquad"
	postgresUser     = "skquad"
	postgresPort     = 5432

	// pgvector, not stock Postgres: the control plane's memory search
	// needs the vector extension.
	defaultPostgresImage = "pgvector/pgvector:pg16"
)

// reconcileBundledPostgres brings up the Postgres this operator owns and
// reports whether it is ready. The api-server and llm-gateway both run
// migrations while starting up and exit when the database is unreachable,
// so the caller gates them on this.
func (r *SkquadPlatformReconciler) reconcileBundledPostgres(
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

// ensurePostgresSecret creates the credentials once and never rewrites
// them. Regenerating the password on a later reconcile would lock the
// control plane out of its own data: the volume keeps the old one.
func (r *SkquadPlatformReconciler) ensurePostgresSecret(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	key := types.NamespacedName{Name: postgresSecretName(p), Namespace: p.Namespace}
	var existing corev1.Secret
	err := r.Get(ctx, key, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}

	password, err := randomPassword()
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels:    labelsFor(p, ComponentPostgres),
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			"database": postgresDatabase,
			"username": postgresUser,
			"password": password,
			"url": fmt.Sprintf("postgres://%s:%s@%s.%s.svc.cluster.local:%d/%s?sslmode=disable",
				postgresUser, password, postgresName(p), p.Namespace, postgresPort, postgresDatabase),
		},
	}
	if err := controllerutil.SetControllerReference(p, secret, r.Scheme); err != nil {
		return err
	}
	return r.Create(ctx, secret)
}

func (r *SkquadPlatformReconciler) ensurePostgresService(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      postgresName(p),
			Namespace: p.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labelsFor(p, ComponentPostgres)
		svc.Spec.Selector = selectorFor(p, ComponentPostgres)
		svc.Spec.ClusterIP = corev1.ClusterIPNone
		svc.Spec.Ports = []corev1.ServicePort{{
			Name:       "postgres",
			Port:       postgresPort,
			TargetPort: intstrFromInt(postgresPort),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(p, svc, r.Scheme)
	})
	return err
}

func (r *SkquadPlatformReconciler) ensurePostgresStatefulSet(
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
			Name:      postgresName(p),
			Namespace: p.Namespace,
		},
	}
	secretName := postgresSecretName(p)
	// volumeClaimTemplates is immutable, so it is set on create only; the
	// mutate function below must not touch it on update.
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sts, func() error {
		sts.Labels = labelsFor(p, ComponentPostgres)
		if sts.CreationTimestamp.IsZero() {
			sts.Spec.Selector = &metav1.LabelSelector{MatchLabels: selectorFor(p, ComponentPostgres)}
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
		sts.Spec.ServiceName = postgresName(p)
		sts.Spec.Replicas = ptrTo(int32(1))
		sts.Spec.Template.Labels = labelsFor(p, ComponentPostgres)
		sts.Spec.Template.Spec.AutomountServiceAccountToken = ptrTo(false)
		sts.Spec.Template.Spec.Containers = []corev1.Container{{
			Name:            "postgres",
			Image:           image,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports: []corev1.ContainerPort{{
				Name:          "postgres",
				ContainerPort: postgresPort,
				Protocol:      corev1.ProtocolTCP,
			}},
			Env: []corev1.EnvVar{
				secretEnv("POSTGRES_DB", secretName, "database"),
				secretEnv("POSTGRES_USER", secretName, "username"),
				secretEnv("POSTGRES_PASSWORD", secretName, "password"),
				{Name: "PGDATA", Value: "/var/lib/postgresql/data/pgdata"},
			},
			VolumeMounts: []corev1.VolumeMount{{
				Name:      "data",
				MountPath: "/var/lib/postgresql/data",
			}},
			Resources: bundled.Resources,
			ReadinessProbe: &corev1.Probe{
				ProbeHandler: corev1.ProbeHandler{
					Exec: &corev1.ExecAction{
						Command: []string{"pg_isready", "-U", postgresUser, "-d", postgresDatabase},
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

	var live appsv1.StatefulSet
	if err := r.Get(ctx, client.ObjectKeyFromObject(sts), &live); err != nil {
		return false, err
	}
	return live.Status.ReadyReplicas >= 1, nil
}

// databaseSecretRef resolves which Secret and key hold the connection URL,
// whichever mode the platform is in.
func databaseSecretRef(p *platformv1alpha1.SkquadPlatform) (name, key string) {
	if p.Spec.Database.Mode == platformv1alpha1.DatabaseExternal {
		ref := p.Spec.Database.External
		k := ref.Key
		if k == "" {
			k = "url"
		}
		return ref.Name, k
	}
	return postgresSecretName(p), "url"
}

// externalDatabaseReachable only checks that the referenced Secret and key
// exist. Dialling the database is the api-server's job, and it fails loudly
// enough on its own.
func (r *SkquadPlatformReconciler) externalDatabaseReady(
	ctx context.Context, p *platformv1alpha1.SkquadPlatform,
) (bool, error) {
	name, key := databaseSecretRef(p)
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

func randomPassword() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating postgres password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func secretEnv(name, secretName, key string) corev1.EnvVar {
	return corev1.EnvVar{
		Name: name,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: secretName},
				Key:                  key,
			},
		},
	}
}

var _ = ctrl.Result{}
