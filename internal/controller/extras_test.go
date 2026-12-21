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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	platformv1alpha1 "github.com/skquad-ai/skquad-platform-operator/api/v1alpha1"
	"github.com/skquad-ai/skquad-platform-operator/internal/components/skquadoperator"
)

var _ = Describe("A platform that converges", func() {
	ctx := context.Background()

	const name = "whole"
	key := types.NamespacedName{Name: name, Namespace: "default"}

	named := func(n string) types.NamespacedName {
		return types.NamespacedName{Name: n, Namespace: "default"}
	}

	core := func() *platformv1alpha1.SkquadPlatform {
		p := validPlatform(name)
		p.Spec.Components.BrowserService.Enabled = ptr.To(false)
		p.Spec.Components.TerminalService.Enabled = ptr.To(false)
		return p
	}

	driveToReady := func(p *platformv1alpha1.SkquadPlatform) {
		GinkgoHelper()
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markPostgresReady(ctx, name)
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-api-server")
		markDeploymentReady(ctx, name+"-llm-gateway")
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-tool-gateway")
		markDeploymentReady(ctx, name+"-fence-canary")
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-web")
		markDeploymentReady(ctx, name+"-embedder")
		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		markDeploymentReady(ctx, name+"-operator")
	}

	AfterEach(func() {
		deletePlatform(ctx, key)
		for _, n := range []string{name + "-postgres", name + "-llm-gateway", name + "-tool-gateway"} {
			_ = k8sClient.Delete(ctx, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"},
			})
		}
	})

	It("reaches Ready and stops asking to be looked at again", func() {
		driveToReady(core())

		result, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeZero())

		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseReady))
		Expect(stored.Status.ComponentsReady).To(Equal("8/8"))
		Expect(meta.IsStatusConditionTrue(stored.Status.Conditions,
			platformv1alpha1.ConditionReady)).To(BeTrue())
	})

	It("gives the skquad operator bind on one role and no other", func() {
		driveToReady(core())

		var role rbacv1.ClusterRole
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: "default:" + name + "-operator",
		}, &role)).To(Succeed())

		var bindRule *rbacv1.PolicyRule
		for i, rule := range role.Rules {
			for _, verb := range rule.Verbs {
				if verb == "bind" {
					bindRule = &role.Rules[i]
				}
			}
		}
		Expect(bindRule).NotTo(BeNil(), "it binds the workspace role into squad namespaces")
		Expect(bindRule.ResourceNames).To(ConsistOf(skquadoperator.AgentWorkspaceExecRole))
	})

	It("lets the skquad operator manage the squad quota", func() {
		driveToReady(core())

		var role rbacv1.ClusterRole
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name: "default:" + name + "-operator",
		}, &role)).To(Succeed())

		var create, named bool
		for _, rule := range role.Rules {
			for _, res := range rule.Resources {
				if res != "resourcequotas" {
					continue
				}
				if len(rule.ResourceNames) == 0 {
					Expect(rule.Verbs).To(ConsistOf("create"))
					create = true
				} else {
					Expect(rule.ResourceNames).To(ConsistOf(skquadoperator.SquadQuotaName))
					Expect(rule.Verbs).To(ConsistOf("get", "patch", "update", "delete"))
					named = true
				}
			}
		}
		Expect(create).To(BeTrue(), "unscoped create on resourcequotas")
		Expect(named).To(BeTrue(), "the mutating verbs stay pinned to the quota's name")
	})

	It("drops back out of Ready when a component stops being ready", func() {
		driveToReady(core())
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())

		By("losing the tool gateway")
		var dep appsv1.Deployment
		Expect(k8sClient.Get(ctx, named(name+"-tool-gateway"), &dep)).To(Succeed())
		dep.Status.ReadyReplicas = 0
		Expect(k8sClient.Status().Update(ctx, &dep)).To(Succeed())

		_, err = reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())

		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseToolPlane))
		Expect(meta.IsStatusConditionTrue(stored.Status.Conditions,
			platformv1alpha1.ConditionReady)).To(BeFalse())
	})

	It("removes both cluster-scoped bindings when the platform goes", func() {
		driveToReady(core())

		for _, n := range []string{"default:" + name + "-api-server", "default:" + name + "-operator"} {
			var binding rbacv1.ClusterRoleBinding
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: n}, &binding)).To(Succeed())
		}

		deletePlatform(ctx, key)

		for _, n := range []string{"default:" + name + "-api-server", "default:" + name + "-operator"} {
			var binding rbacv1.ClusterRoleBinding
			err := k8sClient.Get(ctx, types.NamespacedName{Name: n}, &binding)
			Expect(errors.IsNotFound(err)).To(BeTrue(), n+" must not outlive the platform")
		}

		var shared rbacv1.ClusterRole
		err := k8sClient.Get(ctx, types.NamespacedName{Name: skquadoperator.AgentWorkspaceExecRole}, &shared)
		Expect(errors.IsNotFound(err)).To(BeTrue(), "the last platform takes the shared workspace role with it")
	})

	It("keeps the shared workspace role while another platform uses it", func() {
		driveToReady(core())

		other := validPlatform("extras-other")
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		otherKey := types.NamespacedName{Name: "extras-other", Namespace: "default"}
		_, err := reconcileOnce(ctx, otherKey)
		Expect(err).NotTo(HaveOccurred())

		deletePlatform(ctx, key)

		var shared rbacv1.ClusterRole
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: skquadoperator.AgentWorkspaceExecRole}, &shared)).To(Succeed())

		deletePlatform(ctx, otherKey)
		err = k8sClient.Get(ctx, types.NamespacedName{Name: skquadoperator.AgentWorkspaceExecRole}, &shared)
		Expect(errors.IsNotFound(err)).To(BeTrue())
	})

	It("converges from a half-finished install", func() {
		Expect(k8sClient.Create(ctx, core())).To(Succeed())
		_, err := reconcileOnce(ctx, key)
		Expect(err).NotTo(HaveOccurred())

		markPostgresReady(ctx, name)
		for i := 0; i < 8; i++ {
			r := &SkquadPlatformReconciler{Client: k8sClient, Scheme: k8sClient.Scheme()}
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			for _, n := range []string{"-api-server", "-llm-gateway", "-tool-gateway",
				"-fence-canary", "-web", "-embedder", "-operator"} {
				var dep appsv1.Deployment
				if err := k8sClient.Get(ctx, named(name+n), &dep); err == nil {
					markDeploymentReady(ctx, name+n)
				}
			}
		}

		var stored platformv1alpha1.SkquadPlatform
		Expect(k8sClient.Get(ctx, key, &stored)).To(Succeed())
		Expect(stored.Status.Phase).To(Equal(platformv1alpha1.PhaseReady))
	})
})
