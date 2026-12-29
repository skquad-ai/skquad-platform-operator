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

package components

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

func ReplicasOrOne(replicas *int32) *int32 {
	if replicas == nil {
		return ptr.To(int32(1))
	}
	return replicas
}

func HTTPProbe(path, port string) corev1.ProbeHandler {
	return corev1.ProbeHandler{
		HTTPGet: &corev1.HTTPGetAction{
			Path: path,
			Port: intstr.FromString(port),
		},
	}
}

func DeploymentReadyByKey(ctx context.Context, c client.Client, key types.NamespacedName) (bool, error) {
	var live appsv1.Deployment
	if err := c.Get(ctx, key, &live); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return DeploymentReady(&live), nil
}

func StatefulSetReadyByKey(ctx context.Context, c client.Client, key types.NamespacedName) (bool, error) {
	var live appsv1.StatefulSet
	if err := c.Get(ctx, key, &live); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return live.Status.ReadyReplicas >= 1, nil
}

func DeploymentReady(d *appsv1.Deployment) bool {
	if d.Status.ObservedGeneration < d.Generation {
		return false
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	return d.Status.UpdatedReplicas >= want && d.Status.ReadyReplicas >= want
}

func EnsureServiceAccount(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform, name, component string,
) error {
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: p.Namespace},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, rt.Client, sa, func() error {
		sa.Labels = platform.LabelsFor(p, component)
		return controllerutil.SetControllerReference(p, sa, rt.Scheme)
	})
	return err
}

// DeleteOwned deletes the named object of each given kind in the platform's
// namespace, ignoring those already gone.
func DeleteOwned(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform, name string, kinds ...client.Object,
) error {
	for _, obj := range kinds {
		obj.SetName(name)
		obj.SetNamespace(p.Namespace)
		if err := client.IgnoreNotFound(rt.Delete(ctx, obj)); err != nil {
			return fmt.Errorf("removing %s: %w", name, err)
		}
	}
	return nil
}

func DeletePolicies(ctx context.Context, rt Runtime, namespace string, names ...string) error {
	for _, name := range names {
		policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
		if err := client.IgnoreNotFound(rt.Delete(ctx, policy)); err != nil {
			return fmt.Errorf("removing NetworkPolicy %s: %w", name, err)
		}
	}
	return nil
}

func SecretEnv(name, secretName, key string) corev1.EnvVar {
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

func OptionalSecretEnv(name, secretName, key string) corev1.EnvVar {
	env := SecretEnv(name, secretName, key)
	env.ValueFrom.SecretKeyRef.Optional = ptr.To(true)
	return env
}

func RandomPassword() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating postgres password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
