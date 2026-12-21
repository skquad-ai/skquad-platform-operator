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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/skquad-ai/skquad-platform-operator/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var _ = Describe("Memory defaults", func() {
	It("fills only what the spec leaves open", func() {
		got := platform.WithMemoryDefaults(corev1.ResourceRequirements{}, "128Mi", "512Mi")
		Expect(got.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("128Mi")))
		Expect(got.Limits).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("512Mi")))

		got = platform.WithMemoryDefaults(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
		}, "128Mi", "512Mi")
		Expect(got.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("256Mi")))
		Expect(got.Limits).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("512Mi")))

		got = platform.WithMemoryDefaults(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
		}, "128Mi", "512Mi")
		Expect(got.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("512Mi")))
		Expect(got.Limits).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("2Gi")))
	})

	It("never defaults a limit below the spec's request", func() {
		got := platform.WithMemoryDefaults(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("8Gi")},
		}, "128Mi", "512Mi")
		Expect(got.Limits).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("8Gi")))
	})

	It("keeps other resources untouched", func() {
		got := platform.WithMemoryDefaults(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
		}, "128Mi", "512Mi")
		Expect(got.Requests).To(HaveKeyWithValue(corev1.ResourceCPU, resource.MustParse("100m")))
		Expect(got.Requests).To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("128Mi")))
		Expect(got.Limits).NotTo(HaveKey(corev1.ResourceCPU))
	})

	Describe("on the cluster", func() {
		const name = "res-default"

		key := types.NamespacedName{Name: name, Namespace: "default"}

		AfterEach(func() {
			deletePlatform(ctx, key)
			for _, n := range []string{name + "-postgres", name + "-llm-gateway"} {
				_ = k8sClient.Delete(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
				})
			}
		})

		It("gives every container a memory limit when the spec sets none", func() {
			p := validPlatform(name)
			Expect(k8sClient.Create(ctx, p)).To(Succeed())

			_, err := reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var sts appsv1.StatefulSet
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-postgres", Namespace: "default",
			}, &sts)).To(Succeed())
			Expect(sts.Spec.Template.Spec.Containers[0].Resources.Limits).
				To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("1Gi")))

			markPostgresReady(ctx, name)
			_, err = reconcileOnce(ctx, key)
			Expect(err).NotTo(HaveOccurred())

			var dep appsv1.Deployment
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-api-server", Namespace: "default",
			}, &dep)).To(Succeed())
			Expect(dep.Spec.Template.Spec.Containers[0].Resources.Requests).
				To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("128Mi")))
			Expect(dep.Spec.Template.Spec.Containers[0].Resources.Limits).
				To(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("512Mi")))
		})
	})
})
