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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// validPlatform is the smallest spec the CRD accepts. Anything less is
// rejected by the CEL rules rather than reaching the reconciler.
func validPlatform(name string) *platformv1alpha1.SkquadPlatform {
	return &platformv1alpha1.SkquadPlatform{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: platformv1alpha1.SkquadPlatformSpec{
			Version:  "0.2",
			AuthMode: "oidc",
			OIDC: &platformv1alpha1.OIDCSpec{
				Issuer:   "https://issuer.invalid/realms/skquad",
				Audience: "skquad",
			},
			Database: platformv1alpha1.DatabaseSpec{
				Mode: platformv1alpha1.DatabaseBundled,
			},
		},
	}
}

var _ = Describe("SkquadPlatform Controller", func() {
	Context("When reconciling a platform with a bundled database", func() {
		const resourceName = "test-resource"

		ctx := context.Background()
		key := types.NamespacedName{Name: resourceName, Namespace: "default"}
		pgKey := types.NamespacedName{Name: resourceName + "-postgres", Namespace: "default"}

		reconciler := func() *SkquadPlatformReconciler {
			return &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		}

		BeforeEach(func() {
			resource := &platformv1alpha1.SkquadPlatform{}
			if err := k8sClient.Get(ctx, key, resource); err != nil && errors.IsNotFound(err) {
				Expect(k8sClient.Create(ctx, validPlatform(resourceName))).To(Succeed())
			}
		})

		AfterEach(func() {
			resource := &platformv1alpha1.SkquadPlatform{}
			Expect(k8sClient.Get(ctx, key, resource)).To(Succeed())
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		})

		It("creates the bundled postgres and owns every object it makes", func() {
			_, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &secret)).To(Succeed())
			Expect(secret.Data).To(HaveKey("url"))
			Expect(secret.OwnerReferences).To(HaveLen(1))
			Expect(secret.OwnerReferences[0].Kind).To(Equal("SkquadPlatform"))

			var svc corev1.Service
			Expect(k8sClient.Get(ctx, pgKey, &svc)).To(Succeed())
			Expect(svc.Spec.ClusterIP).To(Equal(corev1.ClusterIPNone))

			var sts appsv1.StatefulSet
			Expect(k8sClient.Get(ctx, pgKey, &sts)).To(Succeed())
			Expect(sts.Spec.Template.Spec.Containers).To(HaveLen(1))
			Expect(sts.Spec.VolumeClaimTemplates).To(HaveLen(1))
		})

		It("holds at the database phase until postgres is ready", func() {
			result, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			// No kubelet runs under envtest, so the StatefulSet never reports
			// a ready replica and the gate must not open.
			Expect(result.RequeueAfter).To(Equal(requeueWhilePending))

			var platform platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &platform)).To(Succeed())
			Expect(platform.Status.Phase).To(Equal(platformv1alpha1.PhaseDatabase))
			Expect(platform.Status.ComponentsReady).To(Equal("0/1"))
			Expect(platform.Status.ObservedGeneration).To(Equal(platform.Generation))
		})

		It("never rewrites the postgres password once it exists", func() {
			_, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			var first corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &first)).To(Succeed())

			_, err = reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			var second corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &second)).To(Succeed())
			// Rewriting it would lock the control plane out of its own
			// data: the volume keeps the password initdb was given.
			Expect(second.Data["password"]).To(Equal(first.Data["password"]))
		})
	})

	Context("When the platform points at an external database", func() {
		const resourceName = "test-external"

		ctx := context.Background()
		key := types.NamespacedName{Name: resourceName, Namespace: "default"}

		AfterEach(func() {
			resource := &platformv1alpha1.SkquadPlatform{}
			if err := k8sClient.Get(ctx, key, resource); err == nil {
				Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "external-db", Namespace: "default"},
			}
			_ = k8sClient.Delete(ctx, secret)
		})

		It("waits for the referenced secret rather than creating a postgres", func() {
			platform := validPlatform(resourceName)
			platform.Spec.Database = platformv1alpha1.DatabaseSpec{
				Mode:     platformv1alpha1.DatabaseExternal,
				External: &platformv1alpha1.SecretKeyRef{Name: "external-db", Key: "url"},
			}
			Expect(k8sClient.Create(ctx, platform)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var sts appsv1.StatefulSet
			err = k8sClient.Get(ctx, types.NamespacedName{
				Name: resourceName + "-postgres", Namespace: "default",
			}, &sts)
			Expect(errors.IsNotFound(err)).To(BeTrue(), "external mode must not create a postgres")

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseDatabase))

			By("supplying the secret")
			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "external-db", Namespace: "default"},
				StringData: map[string]string{"url": "postgres://user@example.invalid/skquad"},
			})).To(Succeed())

			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			Expect(stored.Status.ComponentsReady).To(Equal("1/1"))
		})
	})
})

func reconcileOnce(ctx context.Context, key types.NamespacedName) (reconcile.Result, error) {
	r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
	return r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
}
