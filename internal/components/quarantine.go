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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

const managedByLabel = "app.kubernetes.io/managed-by"
const managedByValue = "skquad-platform-operator"

func EnsureQuarantineNamespace(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform, name, component string,
) error {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	_, err := controllerutil.CreateOrUpdate(ctx, rt.Client, ns, func() error {
		if ns.ResourceVersion != "" && ns.Labels[managedByLabel] != managedByValue {
			return fmt.Errorf("namespace %s exists but does not belong to this operator; remove it or rename the platform", name)
		}
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		for k, v := range platform.LabelsFor(p, component) {
			ns.Labels[k] = v
		}
		for _, mode := range []string{"enforce", "audit", "warn"} {
			ns.Labels["pod-security.kubernetes.io/"+mode] = "restricted"
		}
		return nil
	})
	return err
}

func DeleteQuarantineNamespace(ctx context.Context, rt Runtime, name string) error {
	var ns corev1.Namespace
	if err := rt.Get(ctx, types.NamespacedName{Name: name}, &ns); err != nil {
		return client.IgnoreNotFound(err)
	}
	if ns.Labels[managedByLabel] != managedByValue {
		return nil
	}
	return client.IgnoreNotFound(rt.Delete(ctx, &ns))
}

func EnsureInternalToken(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform, name, component, mirrorNamespace string,
) error {
	key := types.NamespacedName{Name: name, Namespace: p.Namespace}
	var home corev1.Secret
	err := rt.Get(ctx, key, &home)
	if apierrors.IsNotFound(err) {
		token, gerr := RandomPassword()
		if gerr != nil {
			return gerr
		}
		home = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: p.Namespace,
				Labels:    platform.LabelsFor(p, platform.ComponentToolGateway),
			},
			Type:       corev1.SecretTypeOpaque,
			StringData: map[string]string{"token": token},
		}
		if cerr := controllerutil.SetControllerReference(p, &home, rt.Scheme); cerr != nil {
			return cerr
		}
		if cerr := rt.Create(ctx, &home); cerr != nil {
			return cerr
		}
		if gerr := rt.Get(ctx, key, &home); gerr != nil {
			return gerr
		}
	} else if err != nil {
		return err
	}

	if mirrorNamespace == "" {
		return nil
	}
	mirrorKey := types.NamespacedName{Name: name, Namespace: mirrorNamespace}
	var mirror corev1.Secret
	err = rt.Get(ctx, mirrorKey, &mirror)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	mirror = corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: mirrorNamespace,
			Labels:    platform.LabelsFor(p, component),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"token": home.Data["token"]},
	}
	return rt.Create(ctx, &mirror)
}

func EnsureSecretOnce(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform,
	name, namespace, component string, owned bool,
	data func() (map[string]string, error),
) error {
	key := types.NamespacedName{Name: name, Namespace: namespace}
	var existing corev1.Secret
	err := rt.Get(ctx, key, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	stringData, err := data()
	if err != nil {
		return err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels:    platform.LabelsFor(p, component),
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: stringData,
	}
	if owned {
		if err := controllerutil.SetControllerReference(p, secret, rt.Scheme); err != nil {
			return err
		}
	}
	return rt.Create(ctx, secret)
}

func ApiServerStatusRules(deploymentName string) []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups:     []string{"apps"},
			Resources:     []string{"deployments"},
			ResourceNames: []string{deploymentName},
			Verbs:         []string{"get"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"list"},
		},
	}
}

func EnsureApiServerStatusRole(
	ctx context.Context, rt Runtime, p *platformv1alpha1.SkquadPlatform, namespace, deploymentName string,
) error {
	name := platform.ApiServerName(p) + "-status"
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, rt.Client, role, func() error {
		role.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		role.Rules = ApiServerStatusRules(deploymentName)
		return nil
	}); err != nil {
		return err
	}

	binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, rt.Client, binding, func() error {
		binding.Labels = platform.LabelsFor(p, platform.ComponentApiServer)
		binding.RoleRef = rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     name,
		}
		binding.Subjects = []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      platform.ApiServerName(p),
			Namespace: p.Namespace,
		}}
		return nil
	})
	return err
}

// BrowserWorkloadRules is what browser workloads may do inside their
// quarantine namespace: granted to the browser service and delegated by the
// skquad operator, so both must agree on it.
func BrowserWorkloadRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"services"},
			Verbs:     []string{"get", "list", "create", "update", "patch", "delete"},
		},
		{
			APIGroups: []string{""},
			Resources: []string{"pods"},
			Verbs:     []string{"get", "list"},
		},
	}
}
