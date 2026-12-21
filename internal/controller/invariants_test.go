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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/llmgateway"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
)

// resourceVersions reads the current resourceVersion of each object. A
// resourceVersion that does not move is proof the reconciler wrote
// nothing, which is a stronger statement than "the result looks the same".
func resourceVersions(ctx context.Context, objs map[string]client.Object) map[string]string {
	GinkgoHelper()
	out := map[string]string{}
	for name, obj := range objs {
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())
		out[name] = obj.GetResourceVersion()
	}
	return out
}

var _ = Describe("Reconciler invariants", func() {
	ctx := context.Background()

	Context("With a converged control plane", func() {
		const name = "inv"

		key := types.NamespacedName{Name: name, Namespace: "default"}
		ns := "default"

		owned := func() map[string]client.Object {
			return map[string]client.Object{
				"api deployment":     &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server", Namespace: ns}},
				"gateway deployment": &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name + "-llm-gateway", Namespace: ns}},
				"api service":        &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server", Namespace: ns}},
				"internal service":   &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server-internal", Namespace: ns}},
				"gateway service":    &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-llm-gateway", Namespace: ns}},
				"gateway config":     &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name + "-llm-gateway", Namespace: ns}},
				"breakglass config":  &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name + "-breakglass", Namespace: ns}},
				"service account":    &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server", Namespace: ns}},
				"role":               &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server", Namespace: ns}},
				"role binding":       &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name + "-api-server", Namespace: ns}},
				"postgres service":   &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-postgres", Namespace: ns}},
				"postgres sts":       &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name + "-postgres", Namespace: ns}},
			}
		}

		BeforeEach(func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
		})

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: ns},
				})
			}
		})

		It("writes nothing on a repeat reconcile", func() {
			before := resourceVersions(ctx, owned())

			for i := 0; i < 3; i++ {
				_, err := reconcileOnce(ctx, key)
				Expect(err).NotTo(HaveOccurred())
			}

			after := resourceVersions(ctx, owned())
			// An operator that rewrites an object it already agrees with
			// hot-loops: every write wakes its own watch. Equal
			// resourceVersions are the only proof no write happened.
			Expect(after).To(Equal(before))
		})

		It("puts back what someone edits by hand", func() {
			var dep appsv1.Deployment
			depKey := types.NamespacedName{Name: name + "-api-server", Namespace: ns}
			Expect(k8sClient.Get(ctx, depKey, &dep)).To(Succeed())

			dep.Spec.Replicas = ptr.To(int32(7))
			dep.Spec.Template.Spec.Containers[0].Image = "evil/image:latest"
			Expect(k8sClient.Update(ctx, &dep)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			Expect(k8sClient.Get(ctx, depKey, &dep)).To(Succeed())
			// The spec is the source of truth, not whoever edited last.
			Expect(*dep.Spec.Replicas).To(Equal(int32(1)))
			Expect(dep.Spec.Template.Spec.Containers[0].Image).To(ContainSubstring("skquad-api-server"))
		})

		It("owns everything except the two credential secrets", func() {
			for label, obj := range owned() {
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj)).To(Succeed())
				// Anything unowned survives the platform and leaks.
				Expect(obj.GetOwnerReferences()).NotTo(BeEmpty(), label+" must be owned so it is garbage collected")
			}

			// The two exceptions, each deliberate: both are paired with
			// data on a volume that outlives the platform.
			for _, n := range []string{name + "-postgres", name + "-llm-gateway"} {
				var secret corev1.Secret
				Expect(k8sClient.Get(ctx, types.NamespacedName{Name: n, Namespace: ns}, &secret)).To(Succeed())
				Expect(secret.OwnerReferences).To(BeEmpty(), n+" must outlive the platform")
			}
		})

		It("keeps the gateway off the api-server's schema", func() {
			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-llm-gateway", Namespace: ns,
			}, &dep)).To(Succeed())

			var ref *corev1.SecretKeySelector
			for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
				if e.Name == "DATABASE_URL" {
					ref = e.ValueFrom.SecretKeyRef
				}
			}
			Expect(ref).NotTo(BeNil())
			// Both components migrate on startup. Sharing a key here would
			// point them at the same schema and the same tables.
			Expect(ref.Key).To(Equal(platform.LitellmURLKey))
			Expect(ref.Key).NotTo(Equal("url"))
		})

		It("never puts a credential in a pod spec", func() {
			checked := 0
			for _, n := range []string{name + "-api-server", name + "-llm-gateway"} {
				var dep appsv1.Deployment
				Expect(k8sClient.Get(ctx, types.NamespacedName{Name: n, Namespace: ns}, &dep)).To(Succeed())
				for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
					if isCredentialEnv(e.Name) {
						checked++
						// A literal value here is readable by anyone who can
						// get the Deployment, which is a wider set than
						// anyone who can get the Secret.
						Expect(e.Value).To(BeEmpty(), e.Name+" must come from a secretKeyRef, not a literal")
						Expect(e.ValueFrom).NotTo(BeNil(), e.Name+" must come from a secretKeyRef")
					}
				}
			}
			// Without this the loop passes by inspecting nothing, which is
			// how a renamed variable would slip the check.
			Expect(checked).To(BeNumerically(">=", 5),
				"the credential names drifted; this check stopped looking at anything")
		})
	})

	Context("Before the database is ready", func() {
		const name = "inv-order"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		AfterEach(func() {
			deletePlatform(ctx, key)
			_ = k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: name + "-postgres", Namespace: "default"},
			})
		})

		It("creates nothing that would crash-loop against a missing database", func() {
			Expect(k8sClient.Create(ctx, validPlatform(name))).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			// Both run migrations while starting and exit when the database
			// is unreachable. Creating them early would not break anything
			// permanently, but it fills the logs with failures that look
			// like the real problem.
			for _, n := range []string{name + "-api-server", name + "-llm-gateway"} {
				var dep appsv1.Deployment
				err := k8sClient.Get(ctx, types.NamespacedName{Name: n, Namespace: "default"}, &dep)
				Expect(errors.IsNotFound(err)).To(BeTrue(), n+" must wait for the database")
			}

			var stored platformv1alpha1.SkquadPlatform
			Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
			Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseDatabase))
		})
	})

	Context("With an external database", func() {
		const name = "inv-ext"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{"ext-db", name + "-llm-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("reads the user's secret and writes nothing into it", func() {
			Expect(k8sClient.Create(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "ext-db", Namespace: "default"},
				StringData: map[string]string{"url": "postgres://u@example.invalid/skquad"},
			})).To(Succeed())

			p := validPlatform(name)
			p.Spec.Database = platformv1alpha1.DatabaseSpec{
				Mode:     platformv1alpha1.DatabaseExternal,
				External: &platformv1alpha1.SecretKeyRef{Name: "ext-db", Key: "url"},
			}
			Expect(k8sClient.Create(ctx, p)).To(Succeed())
			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var secret corev1.Secret
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: "ext-db", Namespace: "default",
			}, &secret)).To(Succeed())
			// It belongs to whoever created it. Adding a derived key would
			// mean this operator mutates a Secret it does not manage.
			Expect(secret.Data).To(HaveLen(1))
			Expect(secret.Data).NotTo(HaveKey(platform.LitellmURLKey))
			Expect(secret.Annotations).NotTo(HaveKey(llmgateway.KeyIssuedAnnotation))

			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-llm-gateway", Namespace: "default",
			}, &dep)).To(Succeed())
			for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
				if e.Name == "DATABASE_URL" {
					Expect(e.ValueFrom.SecretKeyRef.Name).To(Equal("ext-db"))
				}
			}
		})
	})

	Describe("Image resolution", func() {
		It("prefers a digest over the platform version", func() {
			p := validPlatform("img")
			digest := "sha256:" + stringOfLength(64, 'a')
			spec := platformv1alpha1.ComponentSpec{ImageDigest: digest}

			// A tag can move under a running platform; a digest cannot.
			Expect(platform.ComponentImage(p, platform.RepoApiServer, spec)).
				To(Equal("ghcr.io/skquad-ai/skquad-api-server@" + digest))
		})

		It("uses the platform version as the tag when no digest is pinned", func() {
			p := validPlatform("img")
			Expect(platform.ComponentImage(p, platform.RepoApiServer, platformv1alpha1.ComponentSpec{})).
				To(Equal("ghcr.io/skquad-ai/skquad-api-server:0.2"))
		})

		It("honours a registry override so a mirror repoints every component", func() {
			p := validPlatform("img")
			p.Spec.Registry = "localhost"
			Expect(platform.ComponentImage(p, platform.RepoLlmGateway, platformv1alpha1.ComponentSpec{})).
				To(Equal("localhost/skquad-llm-gateway:0.2"))
		})
	})

	Describe("Component sizing", func() {
		const name = "inv-size"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("carries replicas, placement and resources through to the pod", func() {
			p := validPlatform(name)
			p.Spec.Components.ApiServer.Replicas = ptr.To(int32(3))
			p.Spec.Components.ApiServer.NodeSelector = map[string]string{"disktype": "ssd"}
			p.Spec.Components.ApiServer.Resources = corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			}
			Expect(k8sClient.Create(ctx, p)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())
			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-api-server", Namespace: "default",
			}, &dep)).To(Succeed())

			// A knob the CRD accepts but the reconciler drops is worse than
			// no knob: it reports success and changes nothing.
			Expect(*dep.Spec.Replicas).To(Equal(int32(3)))
			Expect(dep.Spec.Template.Spec.NodeSelector).To(HaveKeyWithValue("disktype", "ssd"))
			Expect(dep.Spec.Template.Spec.Containers[0].Resources.Requests).
				To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("256Mi")))
		})
	})
})

// isCredentialEnv names the variables that must never carry a literal.
func isCredentialEnv(name string) bool {
	switch name {
	case "SKQUAD_DATABASE_URL", "DATABASE_URL", "LITELLM_MASTER_KEY",
		"SKQUAD_LITELLM_MASTER_KEY", "SKQUAD_GATEWAY_CALLBACK_TOKEN",
		"SKQUAD_BREAKGLASS_PASSWORD_HASH", "SKQUAD_BREAKGLASS_JWT_KEY":
		return true
	}
	return false
}

func stringOfLength(n int, c byte) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = c
	}
	return string(b)
}
