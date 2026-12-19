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
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
)

// validPlatform is the smallest spec the CRD accepts. Anything less is
// rejected by the CEL rules rather than reaching the reconciler.
func validPlatform(name string) *platformv1alpha1.SkquadPlatform {
	return &platformv1alpha1.SkquadPlatform{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: platformv1alpha1.SkquadPlatformSpec{
			Namespace: "default",
			Version:   "0.2",
			AuthMode:  "oidc",
			OIDC: &platformv1alpha1.OIDCSpec{
				Issuer:      "https://issuer.invalid/realms/skquad",
				Audience:    "skquad",
				AdminGroups: []string{"skquad-admins"},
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
			deletePlatform(ctx, key)
		})

		It("creates the bundled postgres and owns every object it makes", func() {
			_, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &secret)).To(Succeed())
			Expect(secret.Data).To(HaveKey("url"))

			var svc corev1.Service
			Expect(k8sClient.Get(ctx, pgKey, &svc)).To(Succeed())
			Expect(svc.Spec.ClusterIP).To(Equal(corev1.ClusterIPNone))
			Expect(svc.OwnerReferences).To(HaveLen(1))
			Expect(svc.OwnerReferences[0].Kind).To(Equal("SkquadPlatform"))

			var sts appsv1.StatefulSet
			Expect(k8sClient.Get(ctx, pgKey, &sts)).To(Succeed())
			Expect(sts.OwnerReferences).To(HaveLen(1))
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

		It("leaves the credentials secret unowned so it outlives the platform", func() {
			_, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &secret)).To(Succeed())
			// Owning it would have garbage collection remove it with the
			// platform while the volume survived, pairing a fresh password
			// with old data on the next install of the same name.
			Expect(secret.OwnerReferences).To(BeEmpty())
		})

		It("refuses to build a database it cannot authenticate against", func() {
			_, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())

			By("leaving the volume behind but losing the secret")
			pvc := &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "data-" + resourceName + "-postgres-0",
					Namespace: "default",
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
			}
			Expect(k8sClient.Create(ctx, pvc)).To(Succeed())
			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, pgKey, &secret)).To(Succeed())
			Expect(k8sClient.Delete(ctx, &secret)).To(Succeed())

			// The apiserver's StorageObjectInUseProtection admission adds a
			// finalizer that no controller clears under envtest, so a plain
			// Delete would leave the claim Terminating and every later spec
			// looking at an orphaned volume.
			defer forceDeletePVC(ctx, pvc)

			result, err := reconciler().Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			// Waiting cannot fix this, so it must not requeue on a timer.
			Expect(result.RequeueAfter).To(BeZero())

			By("not generating a password that could never work")
			err = k8sClient.Get(ctx, pgKey, &secret)
			Expect(errors.IsNotFound(err)).To(BeTrue())

			var platform platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &platform)).To(Succeed())
			degraded := meta.FindStatusCondition(platform.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Status).To(Equal(metav1.ConditionTrue))
			Expect(degraded.Reason).To(Equal("OrphanedDatabaseVolume"))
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
			deletePlatform(ctx, key)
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
			// The database counts as ready, and the control plane phase it
			// unblocks adds the two components that are not.
			Expect(stored.Status.ComponentsReady).To(Equal("1/3"))
			Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseControl))
		})
	})

	Context("When the database is ready", func() {
		const resourceName = "test-control-plane"

		ctx := context.Background()
		key := types.NamespacedName{Name: resourceName, Namespace: "default"}
		gwKey := types.NamespacedName{Name: resourceName + "-llm-gateway", Namespace: "default"}
		apiKey := types.NamespacedName{Name: resourceName + "-api-server", Namespace: "default"}

		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, validPlatform(resourceName))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, resourceName)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			deletePlatform(ctx, key)
			_ = k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: resourceName + "-postgres", Namespace: "default"},
			})
			_ = k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: resourceName + "-llm-gateway", Namespace: "default"},
			})
		})

		It("deploys the gateway and the api-server once postgres reports ready", func() {
			var gateway appsv1.Deployment
			Expect(k8sClient.Get(ctx, gwKey, &gateway)).To(Succeed())
			Expect(gateway.OwnerReferences).To(HaveLen(1))
			// LiteLLM migrates on startup; without the startup probe the
			// liveness probe would kill it mid-migration.
			Expect(gateway.Spec.Template.Spec.Containers[0].StartupProbe).NotTo(BeNil())
			// It never calls the Kubernetes API.
			Expect(gateway.Spec.Template.Spec.AutomountServiceAccountToken).To(Equal(ptrTo(false)))

			var api appsv1.Deployment
			Expect(k8sClient.Get(ctx, apiKey, &api)).To(Succeed())
			Expect(api.Spec.Template.Spec.ServiceAccountName).To(Equal(apiKey.Name))

			var internal corev1.Service
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: apiKey.Name + "-internal", Namespace: "default",
			}, &internal)).To(Succeed())

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseControl))
			Expect(stored.Status.ComponentsReady).To(Equal("1/3"))
		})

		It("gives the gateway its own schema so the two migrations cannot collide", func() {
			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: resourceName + "-postgres", Namespace: "default",
			}, &secret)).To(Succeed())
			Expect(string(secret.Data[litellmURLKey])).To(ContainSubstring("schema=litellm"))
			Expect(string(secret.Data["url"])).NotTo(ContainSubstring("schema="))
		})

		It("leaves the master key unowned and never rewrites it", func() {
			var first corev1.Secret
			Expect(k8sClient.Get(ctx, gwKey, &first)).To(Succeed())
			// It encrypts the provider credentials in the database. Garbage
			// collecting it with the platform would leave them unreadable.
			Expect(first.OwnerReferences).To(BeEmpty())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var second corev1.Secret
			Expect(k8sClient.Get(ctx, gwKey, &second)).To(Succeed())
			Expect(second.Data[llmGatewayMasterKeyID]).To(Equal(first.Data[llmGatewayMasterKeyID]))
		})

		It("issues a master key on a fresh install even though the volume exists", func() {
			// A bundled Postgres creates its volume before the gateway
			// phase first runs, so the volume alone must never be read as
			// evidence that a master key was issued and lost. Nothing runs
			// a StatefulSet controller under envtest, so the claim the real
			// cluster would already have is made here.
			pvc := &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "data-" + resourceName + "-postgres-0",
					Namespace: "default",
				},
				Spec: corev1.PersistentVolumeClaimSpec{
					AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources: corev1.VolumeResourceRequirements{
						Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
					},
				},
			}
			Expect(k8sClient.Create(ctx, pvc)).To(Succeed())
			defer forceDeletePVC(ctx, pvc)

			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, gwKey, &secret)).To(Succeed())
			Expect(k8sClient.Delete(ctx, &secret)).To(Succeed())

			By("clearing the record that a key was ever issued")
			pgName := types.NamespacedName{Name: resourceName + "-postgres", Namespace: "default"}
			var pg corev1.Secret
			Expect(k8sClient.Get(ctx, pgName, &pg)).To(Succeed())
			delete(pg.Annotations, gatewayKeyIssuedAnnotation)
			Expect(k8sClient.Update(ctx, &pg)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			Expect(k8sClient.Get(ctx, gwKey, &secret)).To(Succeed())

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			Expect(meta.IsStatusConditionTrue(stored.Status.Conditions,
				platformv1alpha1.ConditionDegraded)).To(BeFalse())
		})

		It("refuses a new master key once one was issued against this database", func() {
			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, gwKey, &secret)).To(Succeed())
			Expect(k8sClient.Delete(ctx, &secret)).To(Succeed())

			result, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			// Waiting cannot fix this, so it must not requeue on a timer.
			Expect(result.RequeueAfter).To(BeZero())

			By("not generating a key that could not decrypt the stored credentials")
			Expect(errors.IsNotFound(k8sClient.Get(ctx, gwKey, &secret))).To(BeTrue())

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			degraded := meta.FindStatusCondition(stored.Status.Conditions, platformv1alpha1.ConditionDegraded)
			Expect(degraded).NotTo(BeNil())
			Expect(degraded.Reason).To(Equal("OrphanedGatewayCredentials"))
		})

		It("grants the api-server nothing cluster-wide but TokenReview", func() {
			var clusterRole rbacv1.ClusterRole
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: "default:" + apiKey.Name,
			}, &clusterRole)).To(Succeed())
			Expect(clusterRole.Rules).To(HaveLen(1))
			Expect(clusterRole.Rules[0].Resources).To(Equal([]string{"tokenreviews"}))
			Expect(clusterRole.Rules[0].Verbs).To(Equal([]string{"create"}))
		})

		It("removes the cluster-scoped RBAC when the platform goes", func() {
			clusterName := types.NamespacedName{Name: "default:" + apiKey.Name}
			var binding rbacv1.ClusterRoleBinding
			Expect(k8sClient.Get(ctx, clusterName, &binding)).To(Succeed())

			deletePlatform(ctx, key)

			// A binding left naming a deleted ServiceAccount would grant
			// again the moment that name reappeared in the namespace.
			err := k8sClient.Get(ctx, clusterName, &binding)
			Expect(errors.IsNotFound(err)).To(BeTrue())
			var clusterRole rbacv1.ClusterRole
			err = k8sClient.Get(ctx, clusterName, &clusterRole)
			Expect(errors.IsNotFound(err)).To(BeTrue())
		})
	})
})

// markPostgresReady fakes what a kubelet would do. Nothing runs pods under
// envtest, so the StatefulSet never reports a ready replica on its own and
// the database gate would never open.
func markPostgresReady(ctx context.Context, platformName string) {
	GinkgoHelper()
	var sts appsv1.StatefulSet
	Expect(k8sClient.Get(ctx, types.NamespacedName{
		Name: platformName + "-postgres", Namespace: "default",
	}, &sts)).To(Succeed())
	sts.Status.Replicas = 1
	sts.Status.ReadyReplicas = 1
	sts.Status.ObservedGeneration = sts.Generation
	Expect(k8sClient.Status().Update(ctx, &sts)).To(Succeed())
}

// deletePlatform deletes the platform and runs the reconciler once more so
// the finalizer clears, leaving nothing for the next spec to trip over.
func deletePlatform(ctx context.Context, key types.NamespacedName) {
	GinkgoHelper()
	var platform platformv1alpha1.SkquadPlatform
	if err := k8sClient.Get(ctx, key, &platform); errors.IsNotFound(err) {
		return
	} else {
		Expect(err).NotTo(HaveOccurred())
	}
	Expect(k8sClient.Delete(ctx, &platform)).To(Succeed())

	_, err := reconcileOnce(ctx, key)
	Expect(err).NotTo(HaveOccurred())

	Eventually(func() bool {
		return errors.IsNotFound(k8sClient.Get(ctx, key, &platform))
	}).Should(BeTrue(), "the finalizer must release the platform")
}

// forceDeletePVC removes the claim and the finalizer holding it, so that a
// spec cannot leak an orphaned volume into the next one.
func forceDeletePVC(ctx context.Context, pvc *corev1.PersistentVolumeClaim) {
	GinkgoHelper()
	Expect(k8sClient.Delete(ctx, pvc)).To(Succeed())

	var stored corev1.PersistentVolumeClaim
	err := k8sClient.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: pvc.Namespace}, &stored)
	if errors.IsNotFound(err) {
		return
	}
	Expect(err).NotTo(HaveOccurred())
	stored.Finalizers = nil
	Expect(k8sClient.Update(ctx, &stored)).To(Succeed())

	Eventually(func() bool {
		err := k8sClient.Get(ctx, types.NamespacedName{Name: pvc.Name, Namespace: pvc.Namespace}, &stored)
		return errors.IsNotFound(err)
	}).Should(BeTrue(), "the claim must be gone before the next spec runs")
}

func reconcileOnce(ctx context.Context, key types.NamespacedName) (reconcile.Result, error) {
	r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
	return r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
}

var _ = Describe("Cluster scope", func() {
	const name = "scope-test"
	const target = "scope-target"

	key := types.NamespacedName{Name: name}

	BeforeEach(func() {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: target}}
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(ctx, ns))).To(Succeed())

		platform := validPlatform(name)
		platform.Spec.Namespace = target
		Expect(k8sClient.Create(ctx, platform)).To(Succeed())
	})

	AfterEach(func() {
		deletePlatform(ctx, key)
		// The credentials Secret is unowned by design, so remove it here.
		_ = k8sClient.Delete(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-postgres", Namespace: target},
		})
	})

	It("installs into spec.namespace and owns what it creates there", func() {
		r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
		_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		var svc corev1.Service
		Expect(k8sClient.Get(ctx,
			types.NamespacedName{Name: name + "-postgres", Namespace: target}, &svc)).To(Succeed())
		Expect(svc.OwnerReferences).To(HaveLen(1))
		Expect(svc.OwnerReferences[0].Name).To(Equal(name))
	})

	It("refuses to move to another namespace", func() {
		var platform platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &platform)).To(Succeed())
		platform.Spec.Namespace = "default"
		Expect(k8sClient.Update(ctx, &platform)).To(MatchError(ContainSubstring("namespace cannot be changed")))
	})
})
